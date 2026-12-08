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

  it('renders vote buttons when track is present', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.getByRole('button', { name: 'Like this track' })).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Dislike this track' })).toBeInTheDocument()
    expect(screen.getByText(/Skip/)).toBeInTheDocument()
  })

  it('does not render vote buttons when no track', () => {
    render(<RoomPlayer track={null} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.queryByRole('button', { name: 'Like this track' })).not.toBeInTheDocument()
  })
})

describe('Player vote buttons', () => {
  it('sends vote=1 when clicking like with no user vote', () => {
    const onVote = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} onVote={onVote} />)
    fireEvent.click(screen.getByRole('button', { name: 'Like this track' }))
    expect(onVote).toHaveBeenCalledWith('abc123', 1)
  })

  it('sends vote=0 when clicking like if already liked (userVote=1)', () => {
    const onVote = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} userVote={1} onVote={onVote} />)
    fireEvent.click(screen.getByRole('button', { name: 'Like this track' }))
    expect(onVote).toHaveBeenCalledWith('abc123', 0)
  })

  it('sends vote=-1 when clicking dislike with no user vote', () => {
    const onVote = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} onVote={onVote} />)
    fireEvent.click(screen.getByRole('button', { name: 'Dislike this track' }))
    expect(onVote).toHaveBeenCalledWith('abc123', -1)
  })

  it('sends vote=0 when clicking dislike if already disliked (userVote=-1)', () => {
    const onVote = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} userVote={-1} onVote={onVote} />)
    fireEvent.click(screen.getByRole('button', { name: 'Dislike this track' }))
    expect(onVote).toHaveBeenCalledWith('abc123', 0)
  })

  it('sends vote=1 when switching from dislike to like', () => {
    const onVote = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} userVote={-1} onVote={onVote} />)
    fireEvent.click(screen.getByRole('button', { name: 'Like this track' }))
    expect(onVote).toHaveBeenCalledWith('abc123', 1)
  })

  it('sends vote=-1 when switching from like to dislike', () => {
    const onVote = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} userVote={1} onVote={onVote} />)
    fireEvent.click(screen.getByRole('button', { name: 'Dislike this track' }))
    expect(onVote).toHaveBeenCalledWith('abc123', -1)
  })

  it('highlights like button when userVote=1', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} userVote={1} />)
    expect(screen.getByRole('button', { name: 'Like this track' })).toHaveClass('vote-btn-active')
  })

  it('highlights dislike button when userVote=-1', () => {
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} userVote={-1} />)
    expect(screen.getByRole('button', { name: 'Dislike this track' })).toHaveClass('vote-btn-active-down')
  })

  it('sends vote even when others already voted', () => {
    const onVote = vi.fn()
    render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} likes={5} dislikes={3} userVote={0} onVote={onVote} />)
    fireEvent.click(screen.getByRole('button', { name: 'Like this track' }))
    expect(onVote).toHaveBeenCalledWith('abc123', 1)
  })
})

describe('Player vote scale', () => {
  it('renders vote scale bar', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(container.querySelector('.vote-scale')).toBeInTheDocument()
    expect(container.querySelector('.vote-bar')).toBeInTheDocument()
  })

  it('shows empty bar when no votes', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(container.querySelector('.vote-bar-like')).not.toBeInTheDocument()
    expect(container.querySelector('.vote-bar-dislike')).not.toBeInTheDocument()
  })

  it('shows full green bar when all likes', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} likes={10} dislikes={0} />)
    const like = container.querySelector('.vote-bar-like') as HTMLElement
    expect(like.style.width).toBe('100%')
    expect(container.querySelector('.vote-bar-dislike')).not.toBeInTheDocument()
  })

  it('shows full red bar when all dislikes', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} likes={0} dislikes={10} />)
    const dislike = container.querySelector('.vote-bar-dislike') as HTMLElement
    expect(dislike.style.width).toBe('100%')
    expect(container.querySelector('.vote-bar-like')).not.toBeInTheDocument()
  })

  it('shows 75% green and 25% red with 3 likes 1 dislike', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} likes={3} dislikes={1} />)
    const like = container.querySelector('.vote-bar-like') as HTMLElement
    const dislike = container.querySelector('.vote-bar-dislike') as HTMLElement
    expect(like.style.width).toBe('75%')
    expect(dislike.style.width).toBe('25%')
  })

  it('shows 25% green and 75% red with 1 like 3 dislikes', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} likes={1} dislikes={3} />)
    const like = container.querySelector('.vote-bar-like') as HTMLElement
    const dislike = container.querySelector('.vote-bar-dislike') as HTMLElement
    expect(like.style.width).toBe('25%')
    expect(dislike.style.width).toBe('75%')
  })

  it('shows 50/50 with equal votes', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} likes={5} dislikes={5} />)
    const like = container.querySelector('.vote-bar-like') as HTMLElement
    const dislike = container.querySelector('.vote-bar-dislike') as HTMLElement
    expect(like.style.width).toBe('50%')
    expect(dislike.style.width).toBe('50%')
  })

  it('scale sits between the like and dislike buttons', () => {
    const { container } = render(<RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    const buttons = container.querySelector('.vote-buttons')
    const children = Array.from(buttons!.children)
    const likeBtn = screen.getByRole('button', { name: 'Like this track' })
    const dislikeBtn = screen.getByRole('button', { name: 'Dislike this track' })
    const scale = container.querySelector('.vote-scale')
    expect(children.indexOf(likeBtn)).toBeLessThan(children.indexOf(scale!))
    expect(children.indexOf(scale!)).toBeLessThan(children.indexOf(dislikeBtn))
  })

  it('resets to empty when track changes and new track has no votes', () => {
    const { container, rerender } = render(
      <RoomPlayer track={mockTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} likes={5} dislikes={3} />
    )
    expect(container.querySelector('.vote-bar-like')).toBeInTheDocument()

    const newTrack: Track = { ...mockTrack, id: 'new1', title: 'New Song' }
    rerender(
      <RoomPlayer track={newTrack} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} likes={0} dislikes={0} />
    )
    expect(container.querySelector('.vote-bar-like')).not.toBeInTheDocument()
    expect(container.querySelector('.vote-bar-dislike')).not.toBeInTheDocument()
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
    const { container } = render(
      <RoomPlayer track={mockTrack} isPlaying={true} position={3} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    const deck = container.querySelectorAll('audio')[0] as HTMLAudioElement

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
    const deck = container.querySelectorAll('audio')[0] as HTMLAudioElement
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

describe('Player gapless playback', () => {
  it('renders two audio decks', () => {
    const { container } = render(
      <RoomPlayer track={mockTrack} isPlaying position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    expect(container.querySelectorAll('audio')).toHaveLength(2)
  })

  it('prefetches the next track into the idle deck', () => {
    const { container } = render(
      <RoomPlayer
        track={mockTrack}
        nextTrack={nextTrack}
        isPlaying
        position={0}
        onPlayback={vi.fn()}
        {...defaultPlayerProps}
      />
    )
    const decks = container.querySelectorAll('audio')
    expect(decks[0].getAttribute('src')).toBe(mockTrack.url)
    expect(decks[1].getAttribute('src')).toBe(nextTrack.url)
  })

  it('leaves the idle deck empty when there is no next track', () => {
    const { container } = render(
      <RoomPlayer track={mockTrack} isPlaying position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />
    )
    expect(container.querySelectorAll('audio')[1].getAttribute('src')).toBeNull()
  })

  it('crossfades near the end: advances the room and enters the crossfade state', () => {
    vi.useFakeTimers()
    try {
      const onPlayback = vi.fn()
      const { container } = render(
        <RoomPlayer
          track={mockTrack}
          nextTrack={nextTrack}
          isPlaying
          position={0}
          onPlayback={onPlayback}
          {...defaultPlayerProps}
        />
      )
      const [deckA, deckB] = container.querySelectorAll('audio')
      Object.defineProperty(deckA, 'duration', { value: 30, configurable: true })
      deckA.currentTime = 28 // 2s left, inside the 3s crossfade window
      Object.defineProperty(deckB, 'readyState', { value: 4, configurable: true })

      act(() => {
        vi.advanceTimersByTime(300)
      })

      expect(onPlayback).toHaveBeenCalledWith('next')
      expect(container.querySelector('.player')).toHaveClass('is-crossfading')
    } finally {
      vi.useRealTimers()
      vi.restoreAllMocks()
    }
  })

  it('does not crossfade a track that is barely longer than the overlap', () => {
    vi.useFakeTimers()
    try {
      const onPlayback = vi.fn()
      const { container } = render(
        <RoomPlayer
          track={mockTrack}
          nextTrack={nextTrack}
          isPlaying
          position={0}
          onPlayback={onPlayback}
          {...defaultPlayerProps}
        />
      )
      const [deckA, deckB] = container.querySelectorAll('audio')
      Object.defineProperty(deckA, 'duration', { value: 4, configurable: true })
      Object.defineProperty(deckA, 'paused', { value: false, configurable: true })
      deckA.currentTime = 3
      Object.defineProperty(deckB, 'readyState', { value: 4, configurable: true })

      act(() => {
        vi.advanceTimersByTime(300)
      })

      expect(onPlayback).not.toHaveBeenCalled()
    } finally {
      vi.useRealTimers()
      vi.restoreAllMocks()
    }
  })
})


describe('RoomPlayer loading state', () => {
  it('shows a loading indicator instead of the empty hint while a track is being added', () => {
    render(<RoomPlayer track={null} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} loading />)
    expect(screen.getByText(/loading track/i)).toBeInTheDocument()
    expect(screen.queryByText('Add a track to start listening together')).not.toBeInTheDocument()
  })

  it('shows the empty hint again when loading ends', () => {
    const { rerender } = render(<RoomPlayer track={null} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} loading />)
    expect(screen.getByText(/loading track/i)).toBeInTheDocument()
    rerender(<RoomPlayer track={null} isPlaying={false} position={0} onPlayback={vi.fn()} {...defaultPlayerProps} />)
    expect(screen.getByText('Add a track to start listening together')).toBeInTheDocument()
  })
})
