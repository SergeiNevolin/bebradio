import { memo, useEffect } from 'react'
import type { Track } from '../../types'
import { formatTime } from '../../lib/format'
import TrackArt from '../media/TrackArt'
import SeekBar from './SeekBar'
import VolumeControl from './VolumeControl'
import { useSyncedPlayer } from '../../hooks/useSyncedPlayer'
import { useVolume } from '../../hooks/useVolume'
import { PlayIcon, SkipIcon, ThumbDownIcon, ThumbUpIcon } from './icons'
import styles from './RoomPlayer.module.css'

interface RoomPlayerProps {
  track: Track | null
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
}

function RoomPlayer({
  track,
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
}: RoomPlayerProps) {
  const { volume, muted, setVolume, toggleMute } = useVolume()

  const {
    audioRef,
    position: localPos,
    duration,
    needsGesture,
    unlock,
    resync,
  } = useSyncedPlayer({
    trackId: track?.id,
    src: track?.url,
    isPlaying,
    serverPosition: position,
    volume,
    muted,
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
        if (isPlaying) resync()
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
  }, [track, isPlaying, volume, resync, setVolume])

  const hasVoted = !!track && skipVoters.includes(currentUserId)
  const skipCount = skipVoters.length
  const voteTotal = likes + dislikes
  const isLoading = !!track && !track.url

  return (
    <div className={styles.player}>
      <audio ref={audioRef} preload="auto" />

      {isLoading && (
        <div className={styles.playerLoadingOverlay} role="status" aria-live="polite">
          <span className={styles.playerLoadingBackdrop} aria-hidden="true" />
          <span className={styles.playerLoadingSpinner} aria-hidden="true" />
          <span className={styles.playerLoadingText}>Загрузка трека…</span>
        </div>
      )}

      {needsGesture && track && (
        <button type="button" className={styles.playerUnlock} onClick={unlock}>
          <PlayIcon size={16} /> Tap to enable sound
        </button>
      )}

      {!track ? (
        <div className={styles.playerEmpty}>Add a track to start listening together</div>
      ) : (
        <>
          <div className={styles.playerHead}>
            <div className={styles.playerCover}>
              <TrackArt
                id={track.id}
                title={track.title}
                thumbnail={track.thumbnail}
                size={128}
                radius={4}
                className={styles.playerThumb}
              />
              <div className={styles.playerCoverTop}>
                <span>{track.source === 'upload' ? 'BEB' : track.source === 'soundcloud' ? 'SC' : track.source === 'youtube' ? 'YT' : 'RADIO'}</span>
                <span>{formatTime(track.duration)}</span>
              </div>
              <div className={styles.playerCoverTitle}>{track.title}<br /><span>—</span><br />{track.artist || 'Unknown artist'}</div>
            </div>
            <div className={styles.playerInfo}>
              <div className={styles.trackKicker}>
                <span className={styles.liveDot} />
                Сейчас играет
              </div>
              <div className={styles.title}>{track.title}</div>
              <div className={styles.artist}>{track.artist || 'Unknown artist'}</div>
              <div className={styles.addedBy}>Added by {track.added_by}</div>
            </div>
          </div>

          <div className={styles.seekWrap}>
            <SeekBar position={localPos} duration={duration} />
          </div>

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
                onClick={() => onPlayback('next', { track_id: track.id })}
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
