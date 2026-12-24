import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import {
  api,
  refreshAuth,
  setAuthToken,
  setUnauthorizedHandler,
  setTokenRefreshedHandler,
  setRefreshForbidden,
} from '../lib/api'

function jsonResponse(status: number, body: unknown): Response {
  return { ok: status >= 200 && status < 300, status, json: () => Promise.resolve(body) } as Response
}

describe('api refresh flow', () => {
  beforeEach(() => {
    localStorage.clear()
    setAuthToken('expired')
    setUnauthorizedHandler(null)
    setTokenRefreshedHandler(null)
    setRefreshForbidden(false)
    vi.stubGlobal('fetch', vi.fn())
  })

  afterEach(() => {
    vi.unstubAllGlobals()
    setAuthToken(null)
    setUnauthorizedHandler(null)
    setTokenRefreshedHandler(null)
    setRefreshForbidden(false)
  })

  it('retries request with new token after refresh on 401', async () => {
    vi.mocked(fetch)
      .mockResolvedValueOnce(jsonResponse(401, { error: 'Not authenticated' }))
      .mockResolvedValueOnce(jsonResponse(200, { token: 'fresh' }))
      .mockResolvedValueOnce(jsonResponse(200, { user: { id: '1', username: 'alice' } }))

    const data = await api.getMe()

    expect(data.user.username).toBe('alice')
    expect(localStorage.getItem('token')).toBe('fresh')
    const calls = vi.mocked(fetch).mock.calls
    expect(calls).toHaveLength(3)
    expect(calls[2][0]).toBe('/api/auth/me')
    expect((calls[2][1] as RequestInit).headers).toMatchObject({
      Authorization: 'Bearer fresh',
    })
  })

  it('shares a single refresh across parallel 401s', async () => {
    vi.mocked(fetch).mockImplementation((url) => {
      const u = String(url)
      if (u.includes('/api/auth/refresh')) {
        return Promise.resolve(jsonResponse(200, { token: 'fresh' }))
      }
      // /me всегда 401: после refresh повтор тоже 401 (второй refresh не нужен)
      return Promise.resolve(jsonResponse(401, { error: 'Not authenticated' }))
    })

    const results = await Promise.allSettled([api.getMe(), api.getMe(), api.getMe()])

    expect(results.every((r) => r.status === 'rejected')).toBe(true)
    const refreshCalls = vi.mocked(fetch).mock.calls.filter(([u]) =>
      String(u).includes('/api/auth/refresh'),
    )
    expect(refreshCalls).toHaveLength(1)
  })

  it('calls unauthorized handler when refresh is rejected (401)', async () => {
    const handler = vi.fn()
    setUnauthorizedHandler(handler)
    vi.mocked(fetch)
      .mockResolvedValueOnce(jsonResponse(401, { error: 'Not authenticated' }))
      .mockResolvedValueOnce(jsonResponse(401, { error: 'Not authenticated' }))
      .mockResolvedValueOnce(jsonResponse(401, { error: 'Not authenticated' }))

    await expect(api.getMe()).rejects.toMatchObject({ status: 401 })
    expect(handler).toHaveBeenCalledTimes(1)
  })

  it('keeps session on transient refresh failure (network down)', async () => {
    const handler = vi.fn()
    setUnauthorizedHandler(handler)
    localStorage.setItem('token', 'expired')
    vi.mocked(fetch)
      .mockResolvedValueOnce(jsonResponse(401, { error: 'Not authenticated' }))
      .mockRejectedValueOnce(new TypeError('network down'))

    await expect(api.getMe()).rejects.toMatchObject({ name: 'RefreshUnavailableError' })
    expect(handler).not.toHaveBeenCalled()
    // access в LS не тронут — следующий запрос попробует refresh снова
    expect(localStorage.getItem('token')).toBe('expired')
  })

  it('keeps session on refresh 503 (backend/redis hiccup)', async () => {
    const handler = vi.fn()
    setUnauthorizedHandler(handler)
    vi.mocked(fetch)
      .mockResolvedValueOnce(jsonResponse(401, { error: 'Not authenticated' }))
      .mockResolvedValueOnce(jsonResponse(503, { error: 'Refresh unavailable' }))

    await expect(api.getMe()).rejects.toMatchObject({ name: 'RefreshUnavailableError' })
    expect(handler).not.toHaveBeenCalled()
  })

  it('does not refresh on login 401', async () => {
    vi.mocked(fetch).mockResolvedValueOnce(jsonResponse(401, { error: 'Bad credentials' }))

    await expect(api.login('a@b.com', 'bad')).rejects.toMatchObject({ status: 401 })
    expect(vi.mocked(fetch)).toHaveBeenCalledTimes(1)
  })

  it('refreshAuth persists token and notifies handler', async () => {
    const onRefreshed = vi.fn()
    setTokenRefreshedHandler(onRefreshed)
    vi.mocked(fetch).mockResolvedValueOnce(jsonResponse(200, { token: 'fresh' }))

    const outcome = await refreshAuth()

    expect(outcome).toEqual({ ok: true, token: 'fresh' })
    expect(localStorage.getItem('token')).toBe('fresh')
    expect(onRefreshed).toHaveBeenCalledWith('fresh')
  })

  it('refreshAuth reports rejected vs transient', async () => {
    vi.mocked(fetch)
      .mockResolvedValueOnce(jsonResponse(401, { error: 'nope' }))
      .mockResolvedValueOnce(jsonResponse(401, { error: 'nope' }))
    expect(await refreshAuth()).toEqual({ ok: false, rejected: true })

    vi.mocked(fetch).mockResolvedValueOnce(jsonResponse(503, { error: 'down' }))
    expect(await refreshAuth()).toEqual({ ok: false, rejected: false })

    vi.mocked(fetch).mockRejectedValueOnce(new TypeError('down'))
    expect(await refreshAuth()).toEqual({ ok: false, rejected: false })
  })

  it('refreshAuth retries once on 401 (multi-tab rotation race)', async () => {
    // соседняя вкладка уже ротировала куку: первый 401, повтор с новым
    // значением из cookie jar — успех, сессия спасена
    vi.mocked(fetch)
      .mockResolvedValueOnce(jsonResponse(401, { error: 'rotated away' }))
      .mockResolvedValueOnce(jsonResponse(200, { token: 'fresh' }))

    const outcome = await refreshAuth()

    expect(outcome).toEqual({ ok: true, token: 'fresh' })
    expect(localStorage.getItem('token')).toBe('fresh')
    expect(vi.mocked(fetch).mock.calls.filter(([u]) => String(u).includes('/api/auth/refresh'))).toHaveLength(2)
  })

  it('login during the quiet-restore retry does not poison the new session', async () => {
    // Как на /register: токена нет, AuthContext запустил restore, получил 401
    // и уснул на 300 мс перед повтором. В это время пользователь успел
    // зарегистрироваться — повтор старого restore прилетает уже с его кукой.
    let refreshCalls = 0
    vi.mocked(fetch).mockImplementation((url) => {
      const u = String(url)
      if (u.includes('/api/auth/refresh')) {
        refreshCalls += 1
        return Promise.resolve(
          refreshCalls === 1
            ? jsonResponse(401, { error: 'Not authenticated' })
            : jsonResponse(200, { token: 'fresh-after-login' }),
        )
      }
      if (u === '/api/auth/login') {
        return Promise.resolve(jsonResponse(200, { token: 'logged-in', user: { id: 'u1' } }))
      }
      return Promise.resolve(jsonResponse(401, { error: 'no' }))
    })

    const restore = refreshAuth()
    // первый 401 получен, refresh ушёл в 300-мс паузу перед повтором
    await new Promise((r) => setTimeout(r, 0))
    expect(refreshCalls).toBe(1)

    await api.login('a@b.com', 'pw')
    localStorage.setItem('token', 'logged-in')

    const outcome = await restore
    expect(outcome).toEqual({ ok: true, token: 'fresh-after-login' })
    expect(localStorage.getItem('token')).toBe('fresh-after-login')
    expect(refreshCalls).toBe(2)
  })

  it('logout during refresh: a late success cannot resurrect the session', async () => {
    localStorage.setItem('token', 'old')
    let resolveRefresh!: (res: Response) => void
    vi.mocked(fetch).mockImplementation((url) => {
      const u = String(url)
      if (u === '/api/auth/refresh') {
        return new Promise<Response>((resolve) => {
          resolveRefresh = resolve
        })
      }
      return Promise.resolve(jsonResponse(200, { ok: true }))
    })

    const pending = refreshAuth()
    expect(resolveRefresh).toBeTypeOf('function')

    await api.logout()
    localStorage.removeItem('token')
    resolveRefresh(jsonResponse(200, { token: 'resurrected' }))

    expect(await pending).toEqual({ ok: false, rejected: true })
    expect(localStorage.getItem('token')).toBeNull()
  })

  it('getAccessExpiry reads exp or returns null', async () => {
    const { getAccessExpiry } = await import('../lib/api')
    const b64 = (o: unknown) => btoa(JSON.stringify(o))
    expect(getAccessExpiry(`h.${b64({ exp: 1700000000 })}.s`)).toBe(1700000000000)
    expect(getAccessExpiry('tok123')).toBeNull()
    expect(getAccessExpiry(`h.${b64({})}.s`)).toBeNull()
    expect(getAccessExpiry('not.a.jwt.at.all.extra')).toBeNull()
  })

  it('visitRoom retries after refresh', async () => {
    vi.mocked(fetch)
      .mockResolvedValueOnce(jsonResponse(401, { error: 'Not authenticated' }))
      .mockResolvedValueOnce(jsonResponse(200, { token: 'fresh' }))
      .mockResolvedValueOnce(jsonResponse(200, { ok: true }))

    await api.visitRoom('room1')

    const calls = vi.mocked(fetch).mock.calls
    expect(calls).toHaveLength(3)
    expect(calls[2][0]).toBe('/api/rooms/room1/visit')
    expect((calls[2][1] as RequestInit).headers).toMatchObject({
      Authorization: 'Bearer fresh',
    })
  })

  it('disables refresh after logout', async () => {
    vi.mocked(fetch).mockResolvedValueOnce(jsonResponse(200, { ok: true }))

    await api.logout()
    const outcome = await refreshAuth()

    expect(outcome).toEqual({ ok: false, rejected: true })
    expect(vi.mocked(fetch)).toHaveBeenCalledTimes(1) // только сам logout
  })
})
