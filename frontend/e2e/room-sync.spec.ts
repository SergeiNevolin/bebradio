import { expect, test, type Browser, type Page } from '@playwright/test'

/**
 * Multi-client room sync and resilience.
 *
 * Everything here needs two independent browser contexts (two users):
 * shared playback, cross-client chat, WS reconnect after a network loss,
 * and the concurrent double-add race. Single-client queue behavior is
 * covered by room-queue-mashup.spec.ts; voting lives in vote.spec.ts
 * (currently disabled — it depends on YouTube).
 *
 * Conventions follow the other suites: short self-made tones (no external
 * network in CI), unique titles per test, and no playing track left behind
 * (short tones drain on their own so the home "popular" list stays quiet).
 */

const BASE = process.env.E2E_BASE_URL || 'http://127.0.0.1:3000'

const uniqueId = () => Math.random().toString(36).slice(2, 8)

/** Builds a small PCM16 mono WAV in memory — no binary fixtures in repo. */
function makeToneWav(seconds = 8, freq = 440): Buffer {
  const rate = 22050
  const n = rate * seconds
  const data = Buffer.alloc(44 + n * 2)
  data.write('RIFF', 0)
  data.writeUInt32LE(36 + n * 2, 4)
  data.write('WAVE', 8)
  data.write('fmt ', 12)
  data.writeUInt32LE(16, 16)
  data.writeUInt16LE(1, 20) // PCM
  data.writeUInt16LE(1, 22) // mono
  data.writeUInt32LE(rate, 24)
  data.writeUInt32LE(rate * 2, 28)
  data.writeUInt16LE(2, 32)
  data.writeUInt16LE(16, 34)
  data.write('data', 36)
  data.writeUInt32LE(n * 2, 40)
  for (let i = 0; i < n; i++) {
    data.writeInt16LE(
      Math.round(16000 * Math.sin((2 * Math.PI * freq * i) / rate)),
      44 + i * 2,
    )
  }
  return data
}

async function register(page: Page, prefix: string): Promise<string> {
  const id = uniqueId()
  const username = `${prefix}-${id}`
  await page.goto(`${BASE}/register`)
  await page.getByPlaceholder('Email').fill(`${prefix}-${id}@e2e.test`)
  await page.getByPlaceholder('Username').fill(username)
  await page.getByPlaceholder('Password').fill('Test123!')
  await page.getByRole('button', { name: 'Register' }).click()
  await expect(page).toHaveURL(`${BASE}/`)
  return username
}

async function uploadTone(page: Page, title: string, seconds = 8) {
  await page.goto(`${BASE}/mashups`)
  await page.getByRole('button', { name: 'Upload', exact: true }).click()

  const modal = page.locator('div.modal')
  await modal.locator('#mashup-file').setInputFiles({
    name: 'tone.wav',
    mimeType: 'audio/wav',
    buffer: makeToneWav(seconds),
  })
  await modal.getByPlaceholder('Track title').fill(title)
  await modal.getByRole('button', { name: 'Upload', exact: true }).click()

  await expect(modal).toBeHidden({ timeout: 120000 })
  await expect(
    page.getByRole('button', { name: `Play ${title}`, exact: true }).first(),
  ).toBeVisible({ timeout: 120000 })
}

/** Same-origin fetch with the page's Bearer token from localStorage. */
async function apiCall(page: Page, method: string, path: string, data?: unknown) {
  return page.evaluate(
    async ({ method: innerMethod, path: innerPath, data: innerData }) => {
      const token = localStorage.getItem('token')
      const res = await fetch(innerPath, {
        method: innerMethod,
        headers: {
          'Content-Type': 'application/json',
          ...(token ? { Authorization: `Bearer ${token}` } : {}),
        },
        body: innerData === undefined ? undefined : JSON.stringify(innerData),
      })
      let body: unknown = null
      try {
        body = await res.json()
      } catch {
        /* non-JSON body */
      }
      return { status: res.status, body }
    },
    { method, path, data },
  )
}

async function libraryIdByTitle(page: Page, query: string, title: string): Promise<string> {
  const list = await apiCall(page, 'GET', `/api/tracks/?sort=recent&limit=20&q=${encodeURIComponent(query)}`)
  expect(list.status).toBe(200)
  const found = (list.body as Array<{ id: string; title: string }>).find((t) => t.title === title)
  expect(found?.id).toBeTruthy()
  return found?.id as string
}

async function createRoom(page: Page, name: string): Promise<string> {
  await page.goto(`${BASE}/rooms`)
  await page.getByRole('button', { name: 'Create Room' }).click()
  await page.getByPlaceholder('Room name').fill(name)
  await page.getByRole('button', { name: 'Create room', exact: true }).click()
  await expect(page).toHaveURL(/\/room\//)
  const code = page.url().split('/room/')[1]
  expect(code).toBeTruthy()
  return code
}

async function audioSrc(page: Page): Promise<string | null> {
  return page.locator('audio').first().getAttribute('src')
}

async function audioTime(page: Page): Promise<number> {
  return page
    .locator('audio')
    .first()
    .evaluate((el) => (el as HTMLAudioElement).currentTime)
}

/** Second user in an isolated context joins the room by code. */
async function joinAsSecondUser(browser: Browser, prefix: string, code: string): Promise<{ ctx: import('@playwright/test').BrowserContext; page: Page }> {
  const ctx = await browser.newContext()
  const page = await ctx.newPage()
  await register(page, prefix)
  await page.goto(`${BASE}/room/${code}`)
  // "2 listening" is only rendered from a server broadcast, so seeing it
  // proves the guest's WS hello was processed and the room has both listeners.
  await expect(page.getByText('2 listening')).toBeVisible({ timeout: 20000 })
  return { ctx, page }
}

/** Both decks currently resolve the same non-empty audio URL. */
async function expectSameAudio(pageA: Page, pageB: Page, timeout = 20000) {
  await expect
    .poll(
      async () => {
        const [a, b] = await Promise.all([audioSrc(pageA), audioSrc(pageB)])
        return a !== null && a === b ? a : null
      },
      { timeout },
    )
    .toMatch(/\/api\/tracks\/.+\/audio/)
}

test.describe('Two listeners share one room', () => {
  test('play the same track and exchange chat', async ({ browser }) => {
    test.slow()
    const suffix = uniqueId()
    const first = `E2E Sync1 ${suffix}`
    const second = `E2E Sync2 ${suffix}`

    const ctxA = await browser.newContext()
    const pageA = await ctxA.newPage()
    await register(pageA, 'sync')
    // Не 8 с, а 12 с: запас на медленный CI, пока оба слушателя обмениваются
    // чатом (кроссфейд начинается за 3 с до конца трека).
    await uploadTone(pageA, first, 12)
    await uploadTone(pageA, second, 12)
    const code = await createRoom(pageA, `Sync Room ${suffix}`)

    const id1 = await libraryIdByTitle(pageA, suffix, first)
    const id2 = await libraryIdByTitle(pageA, suffix, second)

    const { ctx: ctxB, page: pageB } = await joinAsSecondUser(browser, 'syncguest', code)
    try {
      // Ставим треки только когда оба слушателя уже в комнате: иначе на
      // медленном раннере регистрация гостя съедает время коротких тонов.
      expect((await apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id1 })).status).toBe(200)
      expect((await apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id2 })).status).toBe(200)

      // Both decks resolve the same library audio URL.
      await expectSameAudio(pageA, pageB)

      // Chat flows both ways through the room broadcast.
      const msgFromA = `sync-a-${suffix}`
      await pageA.getByPlaceholder('Type a message...').fill(msgFromA)
      await pageA.getByRole('button', { name: 'Send' }).click()
      await expect(pageB.getByText(msgFromA)).toBeVisible({ timeout: 10000 })

      const msgFromB = `sync-b-${suffix}`
      await pageB.getByPlaceholder('Type a message...').fill(msgFromB)
      await pageB.getByRole('button', { name: 'Send' }).click()
      await expect(pageA.getByText(msgFromB)).toBeVisible({ timeout: 10000 })

      // Both tones drain on their own; nothing keeps playing afterwards.
      await expect(pageA.getByText('No tracks yet. Add something above.')).toBeVisible({
        timeout: 60000,
      })
    } finally {
      await ctxB.close()
      await ctxA.close()
    }
  })

  test('survives a connection loss without rewinding', async ({ browser }) => {
    test.slow()
    // Тоны длиннее (20 с) + запас на медленный CI: за 6 с офлайна и пока
    // переподключается WS текущий трек не должен успеть смениться/доиграть.
    test.setTimeout(150_000)
    const suffix = uniqueId()
    const first = `E2E Reconn1 ${suffix}`
    const second = `E2E Reconn2 ${suffix}`

    const ctxA = await browser.newContext()
    const pageA = await ctxA.newPage()
    await register(pageA, 'reconn')
    await uploadTone(pageA, first, 20)
    await uploadTone(pageA, second, 20)
    const code = await createRoom(pageA, `Reconn Room ${suffix}`)
    const id1 = await libraryIdByTitle(pageA, suffix, first)
    const id2 = await libraryIdByTitle(pageA, suffix, second)

    const { ctx: ctxB, page: pageB } = await joinAsSecondUser(browser, 'reconnguest', code)
    try {
      // Оба слушателя на месте — только теперь запускаем короткое окно с тонами.
      expect((await apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id1 })).status).toBe(200)
      expect((await apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id2 })).status).toBe(200)
      await expectSameAudio(pageA, pageB)
      const t0 = await audioTime(pageB)

      // Drop the network: WS dies, the client retries on its timer.
      await ctxB.setOffline(true)
      await pageB.waitForTimeout(6000)
      await ctxB.setOffline(false)

      // Same track on both sides again — no restart, no foreign track.
      await expectSameAudio(pageA, pageB, 25000)

      // No rewind through the outage (2 s tolerance for slew/crossfade).
      const t1 = await audioTime(pageB)
      expect(t1).toBeGreaterThanOrEqual(t0 - 2)

      // And the room still talks to the recovered client.
      const msg = `reconn-ok-${suffix}`
      await pageB.getByPlaceholder('Type a message...').fill(msg)
      await pageB.getByRole('button', { name: 'Send' }).click()
      await expect(pageA.getByText(msg)).toBeVisible({ timeout: 10000 })

      // Both tones drain on their own afterwards.
      await expect(pageA.getByText('No tracks yet. Add something above.')).toBeVisible({
        timeout: 60000,
      })
    } finally {
      await ctxB.close()
      await ctxA.close()
    }
  })
})

test.describe('Queue race safety', () => {
  test('concurrent double add stays a single entry', async ({ browser }) => {
    test.slow()
    const suffix = uniqueId()
    const title = `E2E Race ${suffix}`

    const ctxA = await browser.newContext()
    const pageA = await ctxA.newPage()
    try {
      await register(pageA, 'race')
      await uploadTone(pageA, title)
      const code = await createRoom(pageA, `Race Room ${suffix}`)
      const id = await libraryIdByTitle(pageA, suffix, title)

      // Two POSTs in flight at once — the server serializes check+append.
      const [r1, r2] = await Promise.all([
        apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id }),
        apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id }),
      ])
      expect(r1.status).toBe(200)
      expect(r2.status).toBe(200)

      const room = await apiCall(pageA, 'GET', `/api/rooms/${code}`)
      expect(room.status).toBe(200)
      const queue = (room.body as { queue: Array<{ id: string }> }).queue
      expect(queue.filter((t) => t.id === id)).toHaveLength(1)

      await pageA.goto(`${BASE}/room/${code}`)
      await expect(pageA.getByRole('heading', { name: 'Queue (1)' })).toBeVisible({
        timeout: 15000,
      })
      await expect(pageA.getByText('No tracks yet. Add something above.')).toBeVisible({
        timeout: 60000,
      })
    } finally {
      await ctxA.close()
    }
  })
})

/** Sends one raw WS command with the page's own identity (owner or guest). */
async function sendWsCommand(page: Page, code: string, message: unknown) {
  await page.evaluate(
    async ({ innerCode, innerMessage }) => {
      const token = localStorage.getItem('token') || ''
      const proto = location.protocol === 'https:' ? 'wss:' : 'ws:'
      const params = new URLSearchParams()
      if (token) params.set('token', token)
      const ws = new WebSocket(`${proto}//${location.host}/ws/rooms/${innerCode}?${params.toString()}`)
      await new Promise<void>((resolve, reject) => {
        const timer = setTimeout(() => reject(new Error('ws open timeout')), 5000)
        ws.onopen = () => {
          clearTimeout(timer)
          resolve()
        }
        ws.onerror = () => {
          clearTimeout(timer)
          reject(new Error('ws error'))
        }
      })
      ws.send(JSON.stringify({ action: 'hello', user_id: '', username: 'raw-helper' }))
      ws.send(JSON.stringify(innerMessage))
      await new Promise((r) => setTimeout(r, 150))
      ws.close()
    },
    { innerCode: code, innerMessage: message },
  )
}

test.describe('Server-authoritative switching', () => {
  test('late ended hints and non-controller skips cannot skip the next track', async ({ browser }) => {
    test.slow()
    test.setTimeout(150_000)
    const suffix = uniqueId()
    const titles = [`E2E Auth1 ${suffix}`, `E2E Auth2 ${suffix}`, `E2E Auth3 ${suffix}`]

    const ctxA = await browser.newContext()
    const pageA = await ctxA.newPage()
    await register(pageA, 'auth')
    // Generated tones: 6s + 8s + 6s. Track 2 is the "must not be skipped" one.
    await uploadTone(pageA, titles[0], 6)
    await uploadTone(pageA, titles[1], 8)
    await uploadTone(pageA, titles[2], 6)
    const code = await createRoom(pageA, `Authority Room ${suffix}`)
    const id1 = await libraryIdByTitle(pageA, suffix, titles[0])
    const id2 = await libraryIdByTitle(pageA, suffix, titles[1])
    const id3 = await libraryIdByTitle(pageA, suffix, titles[2])

    const { ctx: ctxB, page: pageB } = await joinAsSecondUser(browser, 'authguest', code)
    try {
      for (const id of [id1, id2, id3]) {
        const res = await apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id })
        expect(res.status).toBe(200)
      }
      const audioA = pageA.locator('audio').first()
      const audioB = pageB.locator('audio').first()
      const srcFor = (id: string) => new RegExp(`/api/tracks/${id}/audio`)

      // Both listeners ended track 1: the room must land on track 2 (not 3).
      await expect(audioA).toHaveAttribute('src', srcFor(id2), { timeout: 30000 })
      await expect(audioB).toHaveAttribute('src', srcFor(id2), { timeout: 30000 })
      await expect(pageA.getByRole('heading', { name: 'Queue (2)' })).toBeVisible()

      // Late "ended" for the already finished track 1 from both listeners,
      // a non-controller "next" (with and without track id) must all be no-ops.
      await sendWsCommand(pageA, code, { action: 'ended', track_id: id1 })
      await sendWsCommand(pageB, code, { action: 'ended', track_id: id1 })
      await sendWsCommand(pageB, code, { action: 'next', track_id: id2 })
      await sendWsCommand(pageB, code, { action: 'next' })
      await pageA.waitForTimeout(700)

      await expect(audioA).toHaveAttribute('src', srcFor(id2))
      await expect(audioB).toHaveAttribute('src', srcFor(id2))
      await expect(pageA.getByRole('heading', { name: 'Queue (2)' })).toBeVisible()

      // The controller may skip the current track by id; the same command
      // replayed with the now-stale id must not skip the following track.
      await sendWsCommand(pageA, code, { action: 'next', track_id: id2 })
      await expect(audioA).toHaveAttribute('src', srcFor(id3), { timeout: 15000 })
      await expect(audioB).toHaveAttribute('src', srcFor(id3), { timeout: 15000 })
      await sendWsCommand(pageA, code, { action: 'next', track_id: id2 })
      await pageA.waitForTimeout(500)
      await expect(audioA).toHaveAttribute('src', srcFor(id3))
      await expect(pageA.getByRole('heading', { name: 'Queue (1)' })).toBeVisible()

      // The last tone plays out and the queue drains on its own.
      await expect(pageA.getByText('No tracks yet. Add something above.')).toBeVisible({ timeout: 30000 })
      await expect(pageB.getByText('No tracks yet. Add something above.')).toBeVisible({ timeout: 15000 })
    } finally {
      await ctxB.close()
      await ctxA.close()
    }
  })
})

test.describe('Reload resync', () => {
  test('a reloaded listener resumes at the shared position instead of restarting', async ({ browser }) => {
    test.slow()
    test.setTimeout(120_000)
    const suffix = uniqueId()
    const first = `E2E Reload1 ${suffix}`
    const second = `E2E Reload2 ${suffix}`
    const ctxA = await browser.newContext()
    const pageA = await ctxA.newPage()
    await register(pageA, 'reload')
    await uploadTone(pageA, first, 10)
    await uploadTone(pageA, second, 8)
    const code = await createRoom(pageA, `Reload Room ${suffix}`)
    const id1 = await libraryIdByTitle(pageA, suffix, first)
    const id2 = await libraryIdByTitle(pageA, suffix, second)
    const { ctx: ctxB, page: pageB } = await joinAsSecondUser(browser, 'reloadguest', code)
    try {
      for (const id of [id1, id2]) {
        expect((await apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id })).status).toBe(200)
      }
      const audioA = pageA.locator('audio').first()
      const audioB = pageB.locator('audio').first()
      const srcFor = (id: string) => new RegExp(`/api/tracks/${id}/audio`)
      await expect(audioA).toHaveAttribute('src', srcFor(id1), { timeout: 15000 })
      await expect(audioB).toHaveAttribute('src', srcFor(id1), { timeout: 15000 })

      await pageA.waitForTimeout(2500)
      const before = await audioTime(pageA)
      expect(before).toBeGreaterThan(1.5)

      await pageB.reload()

      // After reconnect the guest is on the same track near the live position
      // (not restarted from 0): the single deck aligns to the server clock.
      await expect(audioB).toHaveAttribute('src', srcFor(id1), { timeout: 15000 })
      await expect
        .poll(async () => Math.abs((await audioTime(pageB)) - (await audioTime(pageA))), {
          timeout: 10000,
        })
        .toBeLessThan(2)
      const after = await audioTime(pageB)
      expect(after).toBeGreaterThan(1.5)
      expect(after).toBeGreaterThan(before - 1)

      // Both listeners then follow the natural transition to the second tone
      // and the queue drains.
      await expect(audioA).toHaveAttribute('src', srcFor(id2), { timeout: 30000 })
      await expect(audioB).toHaveAttribute('src', srcFor(id2), { timeout: 30000 })
      await expect(pageA.getByText('No tracks yet. Add something above.')).toBeVisible({ timeout: 30000 })
      await expect(pageB.getByText('No tracks yet. Add something above.')).toBeVisible({ timeout: 15000 })
    } finally {
      await ctxB.close()
      await ctxA.close()
    }
  })
})

test.describe('Multi-listener skip vote', () => {
  test('skip vote needs both listeners and advances exactly one track', async ({ browser }) => {
    test.slow()
    test.setTimeout(120_000)
    const suffix = uniqueId()
    const first = `E2E SkipVote1 ${suffix}`
    const second = `E2E SkipVote2 ${suffix}`
    const ctxA = await browser.newContext()
    const pageA = await ctxA.newPage()
    await register(pageA, 'skipvote')
    await uploadTone(pageA, first, 12)
    await uploadTone(pageA, second, 8)
    const code = await createRoom(pageA, `SkipVote Room ${suffix}`)
    const id1 = await libraryIdByTitle(pageA, suffix, first)
    const id2 = await libraryIdByTitle(pageA, suffix, second)
    const { ctx: ctxB, page: pageB } = await joinAsSecondUser(browser, 'skipvoteguest', code)
    try {
      for (const id of [id1, id2]) {
        expect((await apiCall(pageA, 'POST', `/api/rooms/${code}/queue`, { track_id: id })).status).toBe(200)
      }
      const audioA = pageA.locator('audio').first()
      const audioB = pageB.locator('audio').first()
      const srcFor = (id: string) => new RegExp(`/api/tracks/${id}/audio`)
      await expect(audioA).toHaveAttribute('src', srcFor(id1), { timeout: 15000 })
      await expect(audioB).toHaveAttribute('src', srcFor(id1), { timeout: 15000 })

      // One vote out of two listeners is not a strict majority: still track 1.
      await pageA.getByTitle('Vote to skip').click()
      await expect(pageB.getByText(/Skip \(1\)/)).toBeVisible({ timeout: 10000 })
      await pageA.waitForTimeout(400)
      await expect(audioA).toHaveAttribute('src', srcFor(id1))
      await expect(audioB).toHaveAttribute('src', srcFor(id1))

      // The second vote reaches the majority: exactly one advance to track 2.
      await pageB.getByTitle('Vote to skip').click()
      await expect(audioA).toHaveAttribute('src', srcFor(id2), { timeout: 15000 })
      await expect(audioB).toHaveAttribute('src', srcFor(id2), { timeout: 15000 })
      await expect(pageA.getByRole('heading', { name: 'Queue (1)' })).toBeVisible()
      await expect(pageB.getByRole('heading', { name: 'Queue (1)' })).toBeVisible()

      // Track 2 plays out naturally and drains the queue.
      await expect(pageA.getByText('No tracks yet. Add something above.')).toBeVisible({ timeout: 30000 })
      await expect(pageB.getByText('No tracks yet. Add something above.')).toBeVisible({ timeout: 15000 })
    } finally {
      await ctxB.close()
      await ctxA.close()
    }
  })
})

test.describe('Server-driven timeline', () => {
  test('advances to the next tone while nobody is in the room', async ({ page }) => {
    test.slow()
    test.setTimeout(120_000)
    const suffix = uniqueId()
    const first = `E2E Solo1 ${suffix}`
    const second = `E2E Solo2 ${suffix}`
    await register(page, 'solo')
    await uploadTone(page, first, 4)
    await uploadTone(page, second, 10)
    const code = await createRoom(page, `Solo Room ${suffix}`)
    const id1 = await libraryIdByTitle(page, suffix, first)
    const id2 = await libraryIdByTitle(page, suffix, second)
    for (const id of [id1, id2]) {
      expect((await apiCall(page, 'POST', `/api/rooms/${code}/queue`, { track_id: id })).status).toBe(200)
    }
    const srcFor = (id: string) => new RegExp(`/api/tracks/${id}/audio`)
    await expect(page.locator('audio').first()).toHaveAttribute('src', srcFor(id1), { timeout: 15000 })

    // Leave the room: there are no listeners and no connected clients at all.
    // The 4s tone must still finish on the server clock and the room must move
    // to the 10s tone on its own.
    await page.goto(`${BASE}/`)
    await page.waitForTimeout(6000)

    await page.goto(`${BASE}/room/${code}`)
    await expect(page.locator('audio').first()).toHaveAttribute('src', srcFor(id2), { timeout: 10000 })
    await expect(page.getByRole('heading', { name: 'Queue (1)' })).toBeVisible()
    await expect(page.getByText('No tracks yet. Add something above.')).toBeVisible({ timeout: 30000 })
  })
})
