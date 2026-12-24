import { expect, test, type Page } from '@playwright/test'

/**
 * Мобильный адаптив комнат проверяется на моках API/WS: тесту не нужен
 * бэкенд и внешние медиа, поэтому он стабильно ловит регрессии вёрстки.
 */
const rooms = [
  { id: 'ABC123', name: 'Ночной эфир с друзьями', user_count: 12, track_count: 24, is_playing: true, has_password: false },
  { id: 'DEF456', name: 'Тихий вечер', user_count: 4, track_count: 8, is_playing: true, has_password: true },
  { id: 'JKL012', name: 'Дорожная волна', user_count: 23, track_count: 87, is_playing: true, has_password: false },
  { id: 'MNO345', name: 'Инди-четверг', user_count: 2, track_count: 5, is_playing: true, has_password: false },
  { id: 'GHI789', name: 'Музыка для работы', user_count: 0, track_count: 0, is_playing: false, has_password: false },
]

const track = {
  id: 't1', source: 'youtube', title: 'Midnight City — очень длинное название трека, которое проверяет перенос',
  artist: 'M83', url: '', thumbnail: '', duration: 244, added_by: 'Александра', owner_id: 'u1',
  size_bytes: 0, status: 'ready', has_cover: false, plays: 0, likes: 0, created_at: '',
}

const room = {
  id: 'ABC123', kind: 'room', name: 'Ночной эфир с друзьями', owner_id: 'u1',
  queue: [
    track,
    { ...track, id: 't2', title: 'Instant Crush', artist: 'Daft Punk', source: 'soundcloud' },
    { ...track, id: 't3', title: 'Ночной плейлист', artist: 'bebradio', source: 'upload' },
  ],
  current_index: 0, is_playing: true, position: 61, current_track: track, user_count: 12,
  allow_anonymous_add: true, is_private: false, auto_radio: false, has_password: false,
  track_votes: { likes: 8, dislikes: 2 }, skip_voters: ['u2'],
  messages: [
    { id: 'm1', user_id: 'u2', username: 'Илья', text: 'Всем привет! Ставьте что-нибудь бодрое', created_at: 1 },
    { id: 'm2', user_id: 'u1', username: 'Александра', text: 'Уже добавила, ловите 🎵', created_at: 2 },
  ],
}

async function mockRoomApis(page: Page) {
  await page.route('**/api/**', async (route) => {
    const { pathname } = new URL(route.request().url())
    if (pathname === '/api/rooms/ABC123') return route.fulfill({ json: room })
    if (pathname === '/api/rooms') return route.fulfill({ json: rooms })
    if (pathname.startsWith('/api/auth/')) {
      return route.fulfill({ status: 401, json: { detail: 'no session' } })
    }
    return route.fulfill({ json: {} })
  })
  await page.routeWebSocket('**/ws/**', (ws) => {
    ws.onMessage(() => ws.send(JSON.stringify(room)))
  })
}

async function appWidths(page: Page) {
  return page.evaluate(() => {
    const app = document.querySelector('.app') as HTMLElement
    return {
      appScroll: app.scrollWidth,
      appClient: app.clientWidth,
      docScroll: document.documentElement.scrollWidth,
      viewport: window.innerWidth,
    }
  })
}

test.describe('Rooms on a phone', () => {
  test.use({ viewport: { width: 390, height: 844 }, isMobile: true, hasTouch: true })

  test.beforeEach(async ({ page }) => {
    await mockRoomApis(page)
  })

  test('catalog shows a two-column grid without clipping cards or the page', async ({ page }) => {
    await page.goto('/rooms')

    await expect(page.getByRole('heading', { name: 'All rooms' })).toBeVisible()
    const cards = page.getByTestId('room-card')
    await expect(cards).toHaveCount(5)

    const first = await cards.nth(0).boundingBox()
    const second = await cards.nth(1).boundingBox()
    expect(first).not.toBeNull()
    expect(second).not.toBeNull()
    expect(Math.abs(first!.y - second!.y)).toBeLessThanOrEqual(2)
    expect(second!.x).toBeGreaterThan(first!.x + first!.width)

    await expect(cards.nth(0).getByTestId('room-card-code')).toBeVisible()
    await expect(cards.nth(0)).toContainText('12 слушают')
    await expect(cards.nth(0)).toContainText('24 треков')

    const widths = await appWidths(page)
    expect(widths.appScroll).toBeLessThanOrEqual(widths.appClient)
    expect(widths.docScroll).toBeLessThanOrEqual(widths.viewport)
  })

  test('room opens at the player, with collapsible search and chat before queue', async ({ page }) => {
    await page.goto('/room/ABC123')

    await expect(page.getByRole('heading', { name: 'Ночной эфир с друзьями' })).toBeVisible()
    await expect(page.getByRole('button', { name: 'Add track' })).toBeVisible()
    await expect(page.getByPlaceholder('Search', { exact: true })).toBeHidden()

    const box = async (locator: ReturnType<Page['getByText']>) => {
      const b = await locator.boundingBox()
      expect(b).not.toBeNull()
      return b!
    }
    const player = await box(page.getByText('Added by Александра'))
    const addTrack = await box(page.getByRole('button', { name: 'Add track' }))
    const chat = await box(page.getByText('Chat', { exact: true }))
    const queue = await box(page.getByText('Queue (3)', { exact: true }))

    expect(player.y).toBeLessThan(addTrack.y)
    expect(addTrack.y).toBeLessThan(chat.y)
    expect(chat.y).toBeLessThan(queue.y)
    // История чата из WS не должна прокручивать всю страницу к сообщениям.
    expect(await page.locator('.app').evaluate((el) => el.scrollTop)).toBe(0)

    await page.getByRole('button', { name: 'Add track' }).click()
    await expect(page.getByPlaceholder('Search', { exact: true })).toBeVisible()

    const expanded = await appWidths(page)
    expect(expanded.appScroll).toBeLessThanOrEqual(expanded.appClient)
    expect(expanded.docScroll).toBeLessThanOrEqual(expanded.viewport)

    await page.getByRole('button', { name: 'Hide' }).click()
    await expect(page.getByPlaceholder('Search', { exact: true })).toBeHidden()
  })
})
