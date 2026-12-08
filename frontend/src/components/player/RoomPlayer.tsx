import { memo, useCallback, useEffect } from 'react'
import type { Track } from '../../types'
import TrackArt from '../media/TrackArt'
import SeekBar from './SeekBar'
import VolumeControl from './VolumeControl'
import { useGaplessPlayer } from '../../hooks/useGaplessPlayer'
import { useVolume } from '../../hooks/useVolume'
import { PlayIcon, SkipIcon, ThumbDownIcon, ThumbUpIcon } from './icons'
import styles from './RoomPlayer.module.css'

/** Seconds of overlap between tracks. 0 would disable crossfading. */
const CROSSFADE_SECONDS = 3

interface RoomPlayerProps {
  track: Track | null
  nextTrack?: Track | null
  isPlaying: boolean
  position: number
  onPlayback: (action: string, extra?: Record<string, unknown>) => void
  likes: number
  dislikes: number
  userVote: 1 | -1 | 0
  onVote: (trackId: string, vote: 1 | -1 | 0) => void
  onSkipVote: () => void
  skipVoters: string[]
  currentUserId: string
  /** Voting UI (likes/dislikes/skip). Streams disable it. */
  canVote?: boolean
  /** Manual skip button (admin in stream rooms). */
  canSkip?: boolean
  /** Loading indicator while a new track is being resolved (empty queue). */
  loading?: boolean
}

function RoomPlayer({
  track,
  nextTrack,
  isPlaying,
  position,
  onPlayback,
  likes,
  dislikes,
  userVote,
  onVote,
  onSkipVote,
  skipVoters,
  currentUserId,
  canVote = true,
  canSkip = false,
  loading = false,
}: RoomPlayerProps) {
  const onEnded = useCallback(() => onPlayback('next'), [onPlayback])
  // Kept while the hook still accepts it; the server ignores client reports
  // (authoritative wall-clock), so this is intentionally never invoked.
  const onSync = useCallback((_p: number) => {}, [])

  const { volume, muted, setVolume, toggleMute } = useVolume()

  const {
    deckRefs,
    position: localPos,
    duration,
    needsGesture,
    crossfading,
    unlock,
    seek: seekTo,
  } = useGaplessPlayer({
    trackId: track?.id,
    src: track?.url,
    nextTrackId: nextTrack?.id,
    nextSrc: nextTrack?.url,
    isPlaying,
    serverPosition: position,
    volume,
    muted,
    crossfadeSeconds: CROSSFADE_SECONDS,
    onEnded,
    onSync,
  })

  // Keyboard shortcuts: space snaps local playback to the room clock
  // (purely local — it never moves the room, unlike the old sync push),
  // up/down adjust volume.
  useEffect(() => {
    const handleKeyDown = (e: KeyboardEvent) => {
      if (e.target instanceof HTMLInputElement || e.target instanceof HTMLTextAreaElement) return
      if (!track) return

      if (e.code === 'Space') {
        e.preventDefault()
        if (isPlaying) seekTo(position)
      } else if (e.code === 'ArrowUp') {
        e.preventDefault()
        setVolume(volume + 0.1)
      } else if (e.code === 'ArrowDown') {
        e.preventDefault()
        setVolume(volume - 0.1)
      }
    }
    window.addEventListener('keydown', handleKeyDown)
    return () => window.removeEventListener('keydown', handleKeyDown)
  }, [track, isPlaying, position, volume, seekTo, setVolume])

  const hasVoted = !!track && skipVoters.includes(currentUserId)
  const skipCount = skipVoters.length
  const voteTotal = likes + dislikes

  return (
    <div className={`${styles.player}${crossfading ? ' is-crossfading' : ''}`}>
      <audio ref={deckRefs[0]} preload="auto" />
      <audio ref={deckRefs[1]} preload="auto" />

      {needsGesture && track && (
        <button type="button" className={styles.playerUnlock} onClick={unlock}>
          <PlayIcon size={16} /> Tap to enable sound
        </button>
      )}

      {!track ? (
        loading ? (
          <div className={styles.playerLoading}>
            <span className={styles.playerLoadingSpinner} aria-hidden="true" />
            <div className={styles.playerLoadingText}>
              <div className={styles.playerLoadingTitle}>Loading track…</div>
              <div className={styles.playerLoadingHint}>
                The track is being resolved — this can take a few seconds.
              </div>
            </div>
          </div>
        ) : (
          <div className={styles.playerEmpty}>Add a track to start listening together</div>
        )
      ) : (
        <>
          <div className={styles.playerHead}>
            <TrackArt
              id={track.id}
              title={track.title}
              thumbnail={track.thumbnail}
              size={104}
              radius={12}
              className={styles.playerThumb}
            />
            <div className={styles.playerInfo}>
              <div className={styles.title}>{track.title}</div>
              <div className={styles.artist}>{track.artist || 'Unknown artist'}</div>
              <div className={styles.addedBy}>Added by {track.added_by}</div>
            </div>
          </div>

          <SeekBar position={localPos} duration={duration} />

          <div className={styles.playerControls}>
            <VolumeControl
              volume={volume}
              muted={muted}
              onVolume={setVolume}
              onToggleMute={toggleMute}
            />
            <div className={styles.playerControlsGap} />
            {canSkip && (
              <button
                type="button"
                className={styles.playerChip}
                onClick={() => onPlayback('next')}
                title="Skip to next track"
              >
                <SkipIcon size={14} /> Skip
              </button>
            )}
            {canVote && (
              <button
                type="button"
                className={`${styles.playerChip}${hasVoted ? ` ${styles.playerChipOn}` : ''}`}
                onClick={onSkipVote}
                title="Vote to skip"
              >
                <SkipIcon size={14} /> Skip{skipCount > 0 ? ` (${skipCount})` : ''}
              </button>
            )}
          </div>

          {canVote && (
            <div className="vote-buttons">
              <button
                type="button"
                className={`vote-btn ${userVote === 1 ? 'vote-btn-active' : ''}`}
                onClick={() => onVote(track.id, userVote === 1 ? 0 : 1)}
                aria-label="Like this track"
              >
                <ThumbUpIcon size={14} /> {likes}
              </button>
              <div className="vote-scale">
                <div className="vote-bar">
                  {likes > 0 && (
                    <div className="vote-bar-like" style={{ width: `${(likes / voteTotal) * 100}%` }} />
                  )}
                  {dislikes > 0 && (
                    <div
                      className="vote-bar-dislike"
                      style={{ width: `${(dislikes / voteTotal) * 100}%` }}
                    />
                  )}
                </div>
              </div>
              <button
                type="button"
                className={`vote-btn ${userVote === -1 ? 'vote-btn-active-down' : ''}`}
                onClick={() => onVote(track.id, userVote === -1 ? 0 : -1)}
                aria-label="Dislike this track"
              >
                <ThumbDownIcon size={14} /> {dislikes}
              </button>
            </div>
          )}
        </>
      )}
    </div>
  )
}

export default memo(RoomPlayer)
