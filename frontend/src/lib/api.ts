import { getRoomAccess } from './roomAccess'
import type { RoomListItem, StreamFilter, StreamListItem, StreamState, Track } from '../types'

let authToken: string | null = null
let refreshPromise: Promise<RefreshOutcome> | null = null
let unauthorizedHandler: (() => void) | null = null
let tokenRefreshedHandler: ((token: string) => void) | null = null
// после явного logout refresh запрещён: гонка «logout пришёл раньше refresh»
// иначе могла бы ротировать уже отозванную сессию обратно
let refreshForbidden = false
// Поколение сессии: успешный login/register и logout его меняют. Refresh,
// начатый до смены, относится к прошлой сессии и не должен ни писать свой
// токен поверх новой, ни говорить её запросам «сессия мертва».
let authEpoch = 0

function beginSessionChange(): void {
  authEpoch += 1
  refreshPromise = null
}

// для тестов / повторного входа
export function setRefreshForbidden(value: boolean) {
  refreshForbidden = value
}

export function setAuthToken(token: string | null) {
  authToken = token
}

// 401 без возможности обновиться → AuthContext разлогинивает
export function setUnauthorizedHandler(handler: (() => void) | null) {
  unauthorizedHandler = handler
}

// ротированный access → AuthContext синкает state
export function setTokenRefreshedHandler(handler: ((token: string) => void) | null) {
  tokenRefreshedHandler = handler
}

/**
 * Исход refresh: ok — новый access; rejected — сервер явно отказал (401:
 * чужой/протухший/отозванный RT — только тут разлогиниваем);
 * transient — сеть легла или бэкенд чихнул (5xx/503/обрыв): сессию храним,
 * следующий запрос попробует refresh снова.
 */
export type RefreshOutcome =
  | { ok: true; token: string }
  | { ok: false; rejected: boolean }

/** refresh упёрся не в 401, а в сеть/5xx: не разлогин, а «попробуйте снова». */
export class RefreshUnavailableError extends Error {
  constructor() {
    super('Сервер обновления недоступен — проверьте связь и попробуйте снова')
    this.name = 'RefreshUnavailableError'
  }
}

function authHeaders(): Record<string, string> {
  return authToken ? { Authorization: `Bearer ${authToken}` } : {}
}

export class ApiError extends Error {
  constructor(public status: number, message: string) {
    super(message)
    this.name = 'ApiError'
  }
}

// авторизационные мутации: на их 401 refresh не запускаем (иначе логин/логаут
// при неверном пароле ушёл бы в бесконечный refresh)
function isAuthMutation(url: string): boolean {
  const path = url.split('?')[0]
  return (
    path.startsWith('/api/auth/login') ||
    path.startsWith('/api/auth/register') ||
    path.startsWith('/api/auth/refresh') ||
    path.startsWith('/api/auth/logout')
  )
}

// exp access-токена (мс, Unix): нужен проактивному refresh в AuthContext.
// Не-JWT (моки в тестах) → null, тогда живём как раньше — только по факту 401.
export function getAccessExpiry(token: string): number | null {
  const part = token.split('.')[1]
  if (!part) return null
  try {
    const payload = JSON.parse(
      atob(part.replace(/-/g, '+').replace(/_/g, '/')),
    ) as { exp?: unknown }
    return typeof payload.exp === 'number' ? payload.exp * 1000 : null
  } catch {
    return null
  }
}

// single-flight: параллельные 401 делят один POST /api/auth/refresh
export function refreshAuth(): Promise<RefreshOutcome> {
  if (refreshForbidden) return Promise.resolve({ ok: false, rejected: true })
  if (refreshPromise) return refreshPromise

  const epoch = authEpoch
  // snapshot for the quiet-restore case (no token in localStorage yet)
  const tokenAtStart = localStorage.getItem('token')
  // restore получил валидный ответ, но в localStorage уже лежит чужой токен
  let restoredElsewhere = false

  const attempt = async (): Promise<RefreshOutcome> => {
    const apply = async (res: Response): Promise<RefreshOutcome> => {
      if (!res.ok) {
        // 401 — сессия мертва; всё остальное — чих сети/бэкенда, не разлогин
        return { ok: false, rejected: res.status === 401 }
      }
      const data = (await res.json()) as { token?: string }
      if (!data.token) return { ok: false, rejected: true }
      // Пока refresh шёл, сессия сменилась (login/register/logout): токен
      // принадлежит прошлой сессии — не пишем его и не отдаём как «отказ».
      if (epoch !== authEpoch) return { ok: false, rejected: false }
      // while the restore was in flight the user may have logged in or
      // registered — never overwrite that fresh session with the old token
      if (tokenAtStart === null && localStorage.getItem('token') !== null) {
        restoredElsewhere = true
        return { ok: false, rejected: false }
      }
      authToken = data.token
      localStorage.setItem('token', data.token)
      tokenRefreshedHandler?.(data.token)
      return { ok: true, token: data.token }
    }
    try {
      const first = await fetch('/api/auth/refresh', {
        method: 'POST',
        credentials: 'same-origin',
      })
      const outcome = await apply(first)
      // повтор при 401: гонка вкладок — соседняя уже ротировала куку,
      // повтор уходит с новым значением из cookie jar и спасает сессию
      if (outcome.ok || !outcome.rejected || epoch !== authEpoch) return outcome
      await new Promise((r) => setTimeout(r, 300))
      if (epoch !== authEpoch) return { ok: false, rejected: false }
      try {
        const second = await fetch('/api/auth/refresh', {
          method: 'POST',
          credentials: 'same-origin',
        })
        return await apply(second)
      } catch {
        return { ok: false, rejected: false }
      }
    } catch {
      return { ok: false, rejected: false }
    }
  }

  let promise: Promise<RefreshOutcome>
  promise = attempt().then((outcome) => {
    // Сессия сменилась, пока шёл refresh. Его исход описывает старую сессию;
    // ждущие (включая запрос, получивший 401) должны получить refresh уже
    // для текущей, а не «сессия мертва». Если новый refresh уже идёт —
    // примкнём к нему.
    if (epoch !== authEpoch) {
      if (refreshPromise === promise) refreshPromise = null
      return refreshAuth()
    }
    // quiet-restore увидел в localStorage чужой свежий токен — пробуем ещё
    // раз, уже не как restore (tokenAtStart на новом заходе не null).
    if (restoredElsewhere) {
      if (refreshPromise === promise) refreshPromise = null
      return refreshAuth()
    }
    return outcome
  })
  refreshPromise = promise
  // Старый refresh не должен обнулять ссылку на более новый single-flight.
  const release = () => {
    if (refreshPromise === promise) refreshPromise = null
  }
  void promise.then(release, release)
  return promise
}

// 401 → refresh (одна попытка) → повтор; rejected — unauthorizedHandler,
// transient — бросаем RefreshUnavailableError (сессия живёт)
async function withRefresh(fetcher: () => Promise<Response>, url: string): Promise<Response> {
  let res = await fetcher()
  if (res.status === 401 && !isAuthMutation(url)) {
    const outcome = await refreshAuth()
    if (outcome.ok) {
      res = await fetcher()
    } else if (outcome.rejected) {
      unauthorizedHandler?.()
    } else {
      throw new RefreshUnavailableError()
    }
  }
  return res
}

async function request<T>(url: string, options: RequestInit = {}): Promise<T> {
  const res = await withRefresh(
    () =>
      fetch(url, {
        ...options,
        headers: {
          'Content-Type': 'application/json',
          ...authHeaders(),
          ...options.headers,
        },
      }),
    url,
  )
  if (!res.ok) {
    const body = await res.json().catch(() => ({})) as { error?: string }
    throw new ApiError(res.status, body.error || `Request failed (${res.status})`)
  }
  return res.json()
}

// не-JSON запросы с авторизацией (visit/delete/cover) — тот же 401→refresh→retry
async function authFetch(url: string, options: RequestInit, fallbackError: string): Promise<Response> {
  const res = await withRefresh(
    () => fetch(url, { ...options, headers: authHeaders() }),
    url,
  )
  if (!res.ok) {
    const body = (await res.json().catch(() => ({}))) as { error?: string }
    throw new ApiError(res.status, body.error || fallbackError)
  }
  return res
}

// Auth
// Backend response types — shapes match exactly what the Go server returns.
// See: backend/internal/delivery/http/*_handler.go
// See: backend/internal/domain/entity/user.go (PublicProfile / ProfileWithEmail)

interface UserProfile {
  id: string
  username: string
  bio: string
  avatar_url: string
  created_at: number
}

interface UserProfileWithEmail extends UserProfile {
  email: string
  role: string
}

export const api = {
  // ── Auth ────────────────────────────────────────────────────────────
  // POST /api/auth/login → { token, user: ProfileWithEmail() }
  login: async (email: string, password: string) => {
    const data = await request<{ user: UserProfileWithEmail; token: string }>(
      '/api/auth/login', { method: 'POST', body: JSON.stringify({ email, password }) }
    )
    refreshForbidden = false
    beginSessionChange()
    return data
  },

  // POST /api/auth/register → { token, user: ProfileWithEmail() }
  register: async (email: string, username: string, password: string) => {
    const data = await request<{ user: UserProfileWithEmail; token: string }>(
      '/api/auth/register', { method: 'POST', body: JSON.stringify({ email, username, password }) }
    )
    refreshForbidden = false
    beginSessionChange()
    return data
  },

  // GET /api/auth/me → { user: ProfileWithEmail() }
  getMe: () => request<{ user: UserProfileWithEmail }>('/api/auth/me'),

  // POST /api/auth/logout → { ok } (отзыв refresh на сервере, best-effort)
  logout: async () => {
    refreshForbidden = true // с этого момента refresh не пытаемся
    beginSessionChange() // и начатый до logout refresh уже не воскресит сессию
    try {
      await fetch('/api/auth/logout', { method: 'POST', credentials: 'same-origin' })
    } catch {
      // сессию всё равно чистим локально
    }
  },

  // ── Rooms ───────────────────────────────────────────────────────────
  // GET /api/rooms → []map  (raw array, not { rooms: [] }); чанки ?limit=&offset=
  getRooms: (limit = 50, offset = 0) =>
    request<RoomListItem[]>(`/api/rooms?limit=${limit}&offset=${offset}`),

  // GET /api/rooms/recent → []map
  getRecentRooms: () =>
    request<RoomListItem[]>('/api/rooms/recent'),

  // POST /api/rooms → ToDict() + { access }
  createRoom: (name: string, password?: string) =>
    request<{ id: string; name: string; access?: string }>(
      '/api/rooms', { method: 'POST', body: JSON.stringify({ name, password: password || undefined }) }
    ),

  // GET /api/rooms/:roomID → ToDict() or { id, name, locked, has_password }
  getRoomByCode: (code: string) =>
    request<{ id: string; name: string }>(`/api/rooms/${code}`),

  // POST /api/rooms/:roomID/join → { room, username, access }
  joinRoom: (roomId: string, password?: string) =>
    request<{ access: string }>(
      `/api/rooms/${roomId}/join`, { method: 'POST', body: JSON.stringify({ password }) }
    ),

  // GET /api/rooms/:roomID?access= → ToDict()
  getRoom: (roomId: string) => {
    const access = getRoomAccess(roomId)
    const query = access ? `?access=${encodeURIComponent(access)}` : ''
    return request<Record<string, unknown>>(`/api/rooms/${roomId}${query}`)
  },

  // POST /api/rooms/:roomID/visit → { ok: true }
  visitRoom: (roomId: string) =>
    authFetch(`/api/rooms/${roomId}/visit`, { method: 'POST' }, 'Failed to visit room').catch(() => {}),

  // POST /api/rooms/:roomID/queue?access= → track.ToDict()
  // A track is a track: pass either a YouTube { url } (+ optional { source }
  // hint for future providers) or a library { track_id } (mashup/upload
  // today, any library-backed source tomorrow). Old payloads keep working.
  addToQueue: (roomId: string, payload: { source?: string; url?: string; track_id?: string }) => {
    const access = getRoomAccess(roomId)
    const query = access ? `?access=${encodeURIComponent(access)}` : ''
    return request<Track>(
      `/api/rooms/${roomId}/queue${query}`, { method: 'POST', body: JSON.stringify(payload) }
    )
  },
  addTrack: (roomId: string, url: string) =>
    api.addToQueue(roomId, { url }),
  addTrackById: (roomId: string, track_id: string) =>
    api.addToQueue(roomId, { track_id }),

  // POST /api/rooms/:roomID/queue/:trackID/import → 202 Track.ToDict()
  // Admin only: saves a YouTube queue track into the bebradio library
  // (audio + cover). The row starts "processing", poll getTrack for readiness.
  importQueueTrack: (roomId: string, trackId: string) => {
    const access = getRoomAccess(roomId)
    const query = access ? `?access=${encodeURIComponent(access)}` : ''
    return request<Track>(
      `/api/rooms/${roomId}/queue/${trackId}/import${query}`, { method: 'POST' }
    )
  },

  // PATCH /api/rooms/:roomID → ToDict()
  updateRoom: (roomId: string, settings: Record<string, unknown>) =>
    request<Record<string, unknown>>(
      `/api/rooms/${roomId}`, { method: 'PATCH', body: JSON.stringify(settings) }
    ),

  // ── Streams (admin-run 24/7 radio, no voting/password) ──
  // GET /api/streams/ → StreamListItem[]
  getStreams: (limit = 50, offset = 0) =>
    request<StreamListItem[]>(`/api/streams/?limit=${limit}&offset=${offset}`),

  // POST /api/streams/ → StreamState (admins only, enforced server-side)
  createStream: (name: string) =>
    request<StreamState>('/api/streams/', { method: 'POST', body: JSON.stringify({ name }) }),

  // GET /api/streams/:streamID → StreamState
  getStream: (streamId: string) =>
    request<StreamState>(`/api/streams/${streamId}`),

  // DELETE /api/streams/:streamID → { ok: true } (owner/admin)
  deleteStream: (streamId: string) =>
    authFetch(`/api/streams/${streamId}`, { method: 'DELETE' }, 'Не удалось удалить поток').then(() => {}),

  // POST /api/streams/:streamID/queue → track.ToDict() (owner/admin)
  addToStreamQueue: (streamId: string, payload: { source?: string; url?: string; track_id?: string }) =>
    request<Track>(
      `/api/streams/${streamId}/queue`, { method: 'POST', body: JSON.stringify(payload) }
    ),
  addStreamTrackById: (streamId: string, trackId: string) =>
    api.addToStreamQueue(streamId, { track_id: trackId }),
  addStreamTrack: (streamId: string, url: string, source?: string) =>
    api.addToStreamQueue(streamId, { url, source }),

  // PUT /api/streams/:streamID/features/mashup-radio → StreamState
  updateMashupRadio: (
    streamId: string,
    patch: { enabled?: boolean; filter?: Partial<StreamFilter> },
  ) =>
    request<StreamState>(
      `/api/streams/${streamId}/features/mashup-radio`,
      { method: 'PUT', body: JSON.stringify(patch) },
    ),

  // POST /api/streams/:streamID/features/mashup-radio/refill → { added: Track[] }
  triggerStreamRefill: (streamId: string, count = 3) =>
    request<{ added: Track[] }>(
      `/api/streams/${streamId}/features/mashup-radio/refill`,
      { method: 'POST', body: JSON.stringify({ count }) },
    ),

  // DELETE /api/rooms/:roomID → { ok: true }
  deleteRoom: (roomId: string) =>
    authFetch(`/api/rooms/${roomId}`, { method: 'DELETE' }, 'Failed to delete room').then(() => {}),

  // ── Search ──────────────────────────────────────────────────────────
  // POST /api/search → []map  (raw array, not { results: [] })
  // source is one of youtube | soundcloud | zvuk (default youtube).
  searchTracks: (query: string, source: string = 'youtube') =>
    request<Array<{ id: string; title: string; artist: string; url: string; thumbnail: string; duration: number; source?: string }>>(
      '/api/search', { method: 'POST', body: JSON.stringify({ query, source }) }
    ),

  // ── Users ───────────────────────────────────────────────────────────
  // GET /api/users/me → { user: ProfileWithEmail() }
  getMeProfile: () => request<{ user: UserProfileWithEmail }>('/api/users/me'),

  // PUT /api/users/me → { user: ProfileWithEmail() }
  updateMeProfile: (data: { username?: string; bio?: string; avatar_url?: string }) =>
    request<{ user: UserProfileWithEmail }>(
      '/api/users/me', { method: 'PUT', body: JSON.stringify(data) }
    ),

  // GET /api/users/:userID → { user: PublicProfile() }  (NO email field)
  getUser: (userId: string) =>
    request<{ user: UserProfile }>(`/api/users/${userId}`),

  // ── Tracks (uploads library) ──────────────────────────────────────────
  // GET /api/tracks?q=&title=&artist=&owner=&status=&sort=recent|top&limit=&offset= → []Track.ToDict()
  // q = free text over title/artist/uploader; title/artist/owner narrow it down
  // (used by the 24/7 stream filter and server-side mashup search).
  listTracks: (
    q = '',
    sort: 'recent' | 'top' = 'recent',
    limit = 30,
    offset = 0,
    filters?: { title?: string; artist?: string; owner?: string; status?: string },
  ) => {
    const params = new URLSearchParams({
      sort,
      limit: String(limit),
      offset: String(offset),
    })
    if (q) params.set('q', q)
    if (filters?.title) params.set('title', filters.title)
    if (filters?.artist) params.set('artist', filters.artist)
    if (filters?.owner) params.set('owner', filters.owner)
    if (filters?.status) params.set('status', filters.status)
    return request<Track[]>(`/api/tracks/?${params.toString()}`)
  },

  // GET /api/tracks/mine → []Track.ToDict()  (auth)
  myTracks: () => request<Track[]>('/api/tracks/mine'),

  // GET /api/tracks/liked?limit=&offset= → []Track.ToDict()  (auth)
  likedTracks: (limit = 30, offset = 0) =>
    request<Track[]>(`/api/tracks/liked?limit=${limit}&offset=${offset}`),

  // GET /api/tracks/:id → Track.ToDict()
  getTrack: (id: string) => request<Track>(`/api/tracks/${id}`),

  // POST/DELETE /api/tracks/:id/like → { likes, liked }  (auth)
  likeTrack: (id: string) =>
    request<{ likes: number; liked: boolean }>(`/api/tracks/${id}/like`, { method: 'POST' }),
  unlikeTrack: (id: string) =>
    request<{ likes: number; liked: boolean }>(`/api/tracks/${id}/like`, { method: 'DELETE' }),

  // PUT /api/tracks/:id/cover (multipart) → { ok: true }  (auth + owner)
  uploadTrackCover: (id: string, cover: File) => {
    const form = new FormData()
    form.append('file', cover)
    return authFetch(`/api/tracks/${id}/cover`, { method: 'PUT', body: form }, 'Failed to upload cover').then(() => {})
  },

  // DELETE /api/tracks/:id → { ok: true }  (auth + owner)
  deleteTrack: (id: string) =>
    authFetch(`/api/tracks/${id}`, { method: 'DELETE' }, 'Failed to delete track').then(() => {}),

  // PATCH /api/tracks/:id → Track.ToDict()  (auth + owner)
  updateTrack: (id: string, data: { title: string; artist: string }) =>
    request<Track>(`/api/tracks/${id}`, {
      method: 'PATCH',
      body: JSON.stringify(data),
    }),

  // POST /api/tracks (multipart) → 202 Track.ToDict()
  // XHR rather than fetch so the upload exposes progress; the browser sets the
  // multipart boundary, so we must NOT force a Content-Type here.
  uploadTrack: (
    data: { file: File; title: string; artist: string; cover?: File | null },
    onProgress?: (pct: number) => void,
  ) =>
    new Promise<Track>((resolve, reject) => {
      const form = new FormData()
      form.append('title', data.title)
      form.append('artist', data.artist)
      if (data.cover) form.append('cover', data.cover)
      form.append('file', data.file) // file LAST: the Go handler reads title/artist/cover before it
      // 401 → refresh (одна попытка) → повтор; rejected — разлогин через
      // общий handler, transient — RefreshUnavailableError (сессия живёт).
      // Без этого загрузка после простоя (> жизни access) всегда падала в 401.
      const send = (retried: boolean) => {
        const xhr = new XMLHttpRequest()
        xhr.open('POST', '/api/tracks/')
        const headers = authHeaders()
        if (headers.Authorization) xhr.setRequestHeader('Authorization', headers.Authorization)
        xhr.upload.onprogress = (e) => {
          if (e.lengthComputable && onProgress) onProgress(Math.round((e.loaded / e.total) * 100))
        }
        xhr.onload = () => {
          if (xhr.status === 202 || xhr.status === 200) {
            try {
              resolve(JSON.parse(xhr.responseText) as Track)
            } catch {
              reject(new ApiError(xhr.status, 'Malformed server response'))
            }
            return
          }
          if (xhr.status === 401 && !retried) {
            void refreshAuth().then((outcome) => {
              if (outcome.ok) {
                send(true)
              } else {
                if (outcome.rejected) unauthorizedHandler?.()
                reject(
                  outcome.rejected
                    ? new ApiError(xhr.status, 'Not authenticated')
                    : new RefreshUnavailableError(),
                )
              }
            })
            return
          }
          let message = `Upload failed (${xhr.status})`
          try {
            message = (JSON.parse(xhr.responseText) as { error?: string }).error || message
          } catch {
            /* keep default */
          }
          reject(new ApiError(xhr.status, message))
        }
        xhr.onerror = () => reject(new ApiError(0, 'Network error during upload'))
        xhr.send(form)
      }
      send(false)
    }),

  // ── Admin ────────────────────────────────────────────────────────────
  adminSearchUsers: (q: string) =>
    request<Array<{ id: string; username: string; role: string }>>(
      `/api/admin/users?q=${encodeURIComponent(q)}`,
    ),

  adminPromote: (userId: string) =>
    request<{ ok: boolean }>('/api/admin/promote', {
      method: 'POST',
      body: JSON.stringify({ user_id: userId }),
    }),

  adminDemote: (userId: string) =>
    request<{ ok: boolean }>('/api/admin/demote', {
      method: 'POST',
      body: JSON.stringify({ user_id: userId }),
    }),
}
