import { render, screen, act, fireEvent, waitFor } from '@testing-library/react'
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import RoomPlayer from '../components/player/RoomPlayer'
import type { Track } from '../types'

const mockTrack: Track = {
  id: 'abc123',
  source: 'youtube',
  title: 'Test Song',
  artist: 'Test Artist',
  url: 'https://example.com/audio.mp3',
  thumbnail: 'https://example.com/thumb.jpg',
  duration: 210,
  added_by: 'Alice',
  owner_id: '',
  size_bytes: 0,
  status: 'ready',
  has_cover: false,
  plays: 0,
  likes: 0,
  created_at: '',
}

const defaultPlayerProps = {
  likes: 0,
  dislikes: 0,
  userVote: 0 as 1 | -1 | 0,
  onVote: vi.fn(),
  onSkipVote: vi.fn(),
  skipVoters: [],
  currentUserId: 'user1',
}

describe('RoomPlayer', () => {
  it('shows empty message when no track', () => {
    render(<RoomPlayer track={null} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.getByText('Add a track to start listening together')).toBeInTheDocument()
  })

  it('renders track info', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.getByText('Test Song')).toBeInTheDocument()
    expect(screen.getByText('Test Artist')).toBeInTheDocument()
    expect(screen.getByText('Added by Alice')).toBeInTheDocument()
  })

  it('renders thumbnail img with correct src', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    const img = container.querySelector('.playerThumb') as HTMLImageElement
    expect(img).toBeInTheDocument()
    expect(img.src).toBe('https://example.com/thumb.jpg')
  })

  it('renders placeholder art and Unknown artist when missing', () => {
    const bare: Track = { ...mockTrack, thumbnail: '', artist: '' }
    const { container } = render(<RoomPlayer track={bare} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(container.querySelector('img.playerThumb')).not.toBeInTheDocument()
    expect(screen.getByText('T')).toBeInTheDocument()
    expect(screen.getByText('Unknown artist')).toBeInTheDocument()
  })

  it('has audio element', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(document.querySelector('audio')).toBeInTheDocument()
  })

  it('renders the seek bar', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.getByRole('meter', { name: 'Playback position' })).toBeInTheDocument()
    expect(container.querySelector('.seekFill')).toBeInTheDocument()
  })

  it('renders volume control', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.getByTitle('Mute')).toBeInTheDocument()
    expect(document.querySelector('.volumeSlider')).toBeInTheDocument()
  })

  it('does not render prev/next buttons', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.queryByTitle('Previous')).not.toBeInTheDocument()
    expect(screen.queryByTitle('Next')).not.toBeInTheDocument()
  })

  it('does not render controls when no track', () => {
    render(<RoomPlayer track={null} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.queryByTitle('Mute')).not.toBeInTheDocument()
  })

  it('renders only skip controls when track is present', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.queryByRole('button', { name: 'Like this track' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Dislike this track' })).not.toBeInTheDocument()
    expect(screen.getByText(/Skip/)).toBeInTheDocument()
  })

  it('does not render controls when no track', () => {
    render(<RoomPlayer track={null} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.queryByRole('button', { name: 'Like this track' })).not.toBeInTheDocument()
    expect(screen.queryByRole('button', { name: 'Dislike this track' })).not.toBeInTheDocument()
  })
})

  it('does not show the tap-to-play prompt when autoplay is allowed', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={true} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.queryByRole('button', { name: /enable sound/i })).not.toBeInTheDocument()
  })

  it('shows a tap-to-play prompt when the browser blocks autoplay, and clears it on tap', async () => {
    const play = HTMLMediaElement.prototype.play as ReturnType<typeof vi.fn>
    play.mockRejectedValueOnce(new Error('NotAllowedError'))

    render(<RoomPlayer track={mockTrack} isPlaying={true} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)

    const btn = await screen.findByRole('button', { name: /enable sound/i })
    fireEvent.click(btn)

    await waitFor(() =>
      expect(screen.queryByRole('button', { name: /enable sound/i })).not.toBeInTheDocument()
    )
  })

  it('tears down audio when the queue empties (last track skipped)', () => {
    const pauseSpy = vi.spyOn(HTMLMediaElement.prototype, 'pause')
    const { container, rerender } = render(
      <RoomPlayer track={mockTrack} isPlaying={true} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    const audio = container.querySelector('audio') as HTMLAudioElement
    expect(audio.getAttribute('src')).toBe(mockTrack.url)

    pauseSpy.mockClear()
    rerender(
      <RoomPlayer track={null} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )

    expect(pauseSpy).toHaveBeenCalled()
    expect(audio.getAttribute('src')).toBeNull()
  })

  it('stops audio when unmounted (leaving the room)', () => {
    const pauseSpy = vi.spyOn(HTMLMediaElement.prototype, 'pause')
    const loadSpy = vi.spyOn(HTMLMediaElement.prototype, 'load')
    const { container, unmount } = render(
      <RoomPlayer track={mockTrack} isPlaying={true} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    const audio = container.querySelector('audio') as HTMLAudioElement
    expect(audio.getAttribute('src')).toBe(mockTrack.url)

    pauseSpy.mockClear()
    loadSpy.mockClear()
    unmount()

    expect(pauseSpy).toHaveBeenCalled()
    expect(loadSpy).toHaveBeenCalled()
    expect(audio.getAttribute('src')).toBeNull()
  })
function mockAudioPlaying() {
  const originalCreateElement = document.createElement.bind(document)
  document.createElement = ((tag: string) => {
    const el = originalCreateElement(tag)
    if (tag === 'audio') {
      Object.defineProperty(el, 'paused', { value: false, writable: true, configurable: true })
      Object.defineProperty(el, 'currentTime', { value: 0, writable: true, configurable: true })
      Object.defineProperty(el, 'play', { value: vi.fn().mockResolvedValue(undefined), writable: true, configurable: true })
      Object.defineProperty(el, 'pause', { value: vi.fn(), writable: true, configurable: true })
    }
    return el
  }) as typeof document.createElement
}

describe('Player sync (server-authoritative clock)', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    mockAudioPlaying()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('never sends position reports while playing', () => {
    const onPlayback = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={true} position={0} onPlayback={onPlayback} {...defaultPlayerProps} />)

    act(() => {
      vi.advanceTimersByTime(15000)
    })

    expect(onPlayback).not.toHaveBeenCalled()
  })

  it('sends nothing when paused', () => {
    const onPlayback = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={onPlayback} {...defaultPlayerProps} />)

    act(() => {
      vi.advanceTimersByTime(15000)
    })

    expect(onPlayback).not.toHaveBeenCalled()
  })

  it('spacebar snaps local playback to the room clock without touching the network', () => {
    const onPlayback = vi.fn()
    const { container } = render(
      <RoomPlayer track={mockTrack} isPlaying={true} position={50} onPlayback={onPlayback} {...defaultPlayerProps} />
    )

    fireEvent.keyDown(document.body, { code: 'Space' })

    const deck = container.querySelectorAll('audio')[0] as HTMLAudioElement
    expect(deck.currentTime).toBe(50)
    expect(onPlayback).not.toHaveBeenCalled()
  })
})

function mockAudioBuffered() {
  const originalCreateElement = document.createElement.bind(document)
  document.createElement = ((tag: string) => {
    const el = originalCreateElement(tag)
    if (tag === 'audio') {
      Object.defineProperty(el, 'paused', { value: false, writable: true, configurable: true })
      Object.defineProperty(el, 'currentTime', { value: 0, writable: true, configurable: true })
      Object.defineProperty(el, 'readyState', { value: 4, writable: true, configurable: true })
      Object.defineProperty(el, 'play', { value: vi.fn().mockResolvedValue(undefined), writable: true, configurable: true })
      Object.defineProperty(el, 'pause', { value: vi.fn(), writable: true, configurable: true })
    }
    return el
  }) as typeof document.createElement
}

describe('Player drift convergence', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    mockAudioBuffered()
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  it('slews instead of snapping on small drift', () => {
    const { container, rerender } = render(
      <RoomPlayer track={mockTrack} isPlaying={true} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    const deck = container.querySelector('audio') as HTMLAudioElement
    // A later server snapshot is 3s ahead of the local audio: small enough to
    // converge by an inaudible rate change instead of seeking.
    deck.currentTime = 0
    rerender(
      <RoomPlayer track={mockTrack} isPlaying={true} position={3} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )

    act(() => {
      vi.advanceTimersByTime(300)
    })

    // 3s behind: converge at inaudible fast rate, media time untouched.
    expect(deck.playbackRate).toBeCloseTo(1.04)
    expect(deck.currentTime).toBe(0)
  })

  it('snaps on large gaps (reconnect)', () => {
    const { container } = render(
      <RoomPlayer track={mockTrack} isPlaying={true} position={100} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    const deck = container.querySelector('audio') as HTMLAudioElement
    expect(deck.currentTime).toBe(100)
    expect(deck.playbackRate).toBe(1)
  })
})

describe('Player seeking', () => {
  it('renders a Skip chip in the control row that votes to skip', () => {
    const onSkipVote = vi.fn()
    render(
      <RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} onSkipVote={onSkipVote} skipVoters={['x']} />
    )
    const skip = screen.getByRole('button', { name: /skip \(1\)/i })
    expect(skip).toHaveClass('playerChip')
    fireEvent.click(skip)
    expect(onSkipVote).toHaveBeenCalled()
  })
})

const nextTrack: Track = {
  id: 'next99',
  source: 'youtube',
  title: 'Next Song',
  artist: 'Next Artist',
  url: 'https://example.com/next.mp3',
  thumbnail: '',
  duration: 180,
  added_by: 'Bob',
  owner_id: '',
  size_bytes: 0,
  status: 'ready',
  has_cover: false,
  plays: 0,
  likes: 0,
  created_at: '',
}

describe('Player track sync', () => {
  it('renders a single audio deck', () => {
    const { container } = render(
      <RoomPlayer track={mockTrack} isPlaying position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    expect(container.querySelectorAll('audio')).toHaveLength(1)
  })

  it('loads the current track source and switches it when the track changes', () => {
    const { container, rerender } = render(
      <RoomPlayer track={mockTrack} isPlaying position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    const deck = container.querySelector('audio') as HTMLAudioElement
    expect(deck.getAttribute('src')).toBe(mockTrack.url)

    rerender(
      <RoomPlayer track={nextTrack} isPlaying position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    expect(deck.getAttribute('src')).toBe(nextTrack.url)
  })

  it('never advances the queue itself when the audio element ends', () => {
    const onPlayback = vi.fn()
    const { container } = render(
      <RoomPlayer track={mockTrack} isPlaying position={0} onPlayback={onPlayback} {...defaultPlayerProps} />
    )
    const deck = container.querySelector('audio') as HTMLAudioElement

    // The server clock is the only thing that moves the room to the next
    // track: the client sends nothing on ended (no "next", no timing hint).
    fireEvent(deck, new Event('ended'))
    fireEvent(deck, new Event('ended'))
    expect(onPlayback).not.toHaveBeenCalled()
  })

  it('shows a loading overlay with a spinner above the whole card and keeps the timeline', () => {
    const pending: Track = { ...mockTrack, url: '' }
    const { container } = render(
      <RoomPlayer track={pending} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    expect(screen.getByText('Загрузка трека…')).toBeInTheDocument()
    // The timeline stays rendered underneath; the loading state is an overlay
    // covering the entire player card, not a replacement for the seek bar.
    expect(container.querySelector('.seekFill')).toBeInTheDocument()
    const overlay = container.querySelector('.playerLoadingOverlay')
    expect(overlay).toBeInTheDocument()
    expect(overlay?.querySelector('.playerLoadingSpinner')).toBeInTheDocument()
    expect(overlay).toContainElement(screen.getByText('Загрузка трека…'))
    expect((container.querySelector('audio') as HTMLAudioElement).getAttribute('src')).toBeNull()
  })

  it('sends track_id with the manual skip command', () => {
    const onPlayback = vi.fn()
    render(
      <RoomPlayer
        track={mockTrack}
        isPlaying
        position={0}
        onPlayback={onPlayback}
        canSkip
        canVote={false}
        {...defaultPlayerProps}
      />
    )
    fireEvent.click(screen.getByTitle('Skip to next track'))
    expect(onPlayback).toHaveBeenCalledWith('next', { track_id: mockTrack.id })
  })
})
