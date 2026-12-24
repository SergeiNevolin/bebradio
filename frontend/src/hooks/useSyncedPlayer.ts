import { useCallback, useEffect, useRef, useState } from 'react'
import type { RefObject } from 'react'

interface SyncedPlayerOptions {
  /** Current track id; a change loads the new source. */
  trackId: string | undefined
  /** Playable stream URL for the current track ('' while it is being prepared). */
  src: string | undefined
  /** Whether the room's shared playback clock is running. */
  isPlaying: boolean
  /** Authoritative position (seconds) from the latest server snapshot. */
  serverPosition: number
  /** Target volume 0–1. */
  volume: number
  /** Whether playback is muted. */
  muted: boolean
}

export interface SyncedPlayer {
  /** The single audio element. */
  audioRef: RefObject<HTMLAudioElement>
  /** Local media position for the seek bar (seconds). */
  position: number
  duration: number
  /** True when the browser blocked autoplay and a user gesture is needed. */
  needsGesture: boolean
  /** Retry playback after a user gesture. */
  unlock: () => void
  /** Snap local playback to the shared room clock (no network call). */
  resync: () => void
  /** Local-only seek (does not move the room clock). */
  seek: (seconds: number) => void
}

const TICK_INTERVAL_MS = 250
/** Don't touch playbackRate for tiny gaps (measurement noise). */
const DRIFT_TOLERANCE_S = 0.3
/** Beyond this gap slewing is pointless — snap (join, reconnect, seek). */
const DRIFT_SNAP_S = 5
/** Converge faster/slower than the room clock; small enough to stay inaudible. */
const SLEW_FAST_RATE = 1.04
const SLEW_SLOW_RATE = 0.96

/**
 * Single-deck room player that follows the server's shared wall-clock.
 *
 * Design (deliberately simple):
 *  - The server is the only source of truth for what plays and when. The
 *    client never advances the queue and never reports timing: the server
 *    clock alone decides when the track is over.
 *  - A server snapshot gives (position, trackId). Between snapshots the
 *    position is extrapolated locally with `Date.now()`.
 *  - Small drift is corrected by a gentle playbackRate slew; a large jump
 *    (join, reconnect, controller seek, new track) is applied by seeking.
 *  - Buffering is respected: while the media has no data the ticker does not
 *    seek (which would cause rebuffer loops) and just waits for it to play.
 */
export function useSyncedPlayer({
  trackId,
  src,
  isPlaying,
  serverPosition,
  volume,
  muted,
}: SyncedPlayerOptions): SyncedPlayer {
  const audioRef = useRef<HTMLAudioElement>(null)
  const [position, setPosition] = useState(0)
  const [duration, setDuration] = useState(0)
  const [needsGesture, setNeedsGesture] = useState(false)

  const effVol = muted ? 0 : volume

  // Live values for timers/listeners, kept out of effect dependency lists.
  const paramsRef = useRef({ trackId, src, isPlaying, effVol })
  paramsRef.current = { trackId, src, isPlaying, effVol }

  // Last server sample + local receipt time. Between snapshots the shared
  // clock is extrapolated from here, so a quiet room (no broadcasts) never
  // looks like drift and a chatty room never re-baselines the audio wrongly.
  const clockRef = useRef({ pos: 0, at: 0 })
  // What is loaded in the single audio element.
  const loadedRef = useRef<{ trackId?: string; src?: string }>({})
  // A freshly loaded source must be positioned on the room clock once its
  // metadata is available (setting currentTime before metadata is unreliable).
  const pendingAlignRef = useRef(false)

  const targetNow = useCallback(() => {
    const c = clockRef.current
    if (!paramsRef.current.isPlaying || !c.at) return Math.max(0, c.pos)
    return Math.max(0, c.pos + (Date.now() - c.at) / 1000)
  }, [])

  // Move the audio element to the current room-clock position. Only valid
  // once metadata is available.
  const alignToClock = useCallback(() => {
    const audio = audioRef.current
    const p = paramsRef.current
    if (!audio || !p.src) return
    if (loadedRef.current.trackId !== p.trackId) return
    // Before metadata exists a seek can only seed the default start position;
    // whether it sticks is browser-dependent, so loadedmetadata re-aligns.
    // Outside of a fresh load, require metadata to avoid guessing.
    if (audio.readyState < 1 && !pendingAlignRef.current) return
    const desired = targetNow()
    const dur =
      Number.isFinite(audio.duration) && audio.duration > 0 ? audio.duration : undefined
    const target = dur !== undefined ? Math.min(desired, Math.max(0, dur - 0.05)) : desired
    try {
      audio.currentTime = target
    } catch {
      return
    }
    audio.playbackRate = 1
    // Keep the pending flag until real metadata arrived (loadedmetadata
    // re-aligns); once metadata exists the position is final.
    if (audio.readyState >= 1) pendingAlignRef.current = false
    setPosition(target)
  }, [targetNow])

  const attemptPlay = useCallback(() => {
    const audio = audioRef.current
    if (!audio) return
    let result: Promise<void> | undefined
    try {
      result = audio.play()
    } catch {
      setNeedsGesture(true)
      return
    }
    if (result && typeof result.then === 'function') {
      result.then(
        () => setNeedsGesture(false),
        (err: unknown) => {
          const name = (err as { name?: string } | null)?.name
          // Interrupted play() calls (source swap, pause) are expected and
          // must not show the "enable sound" prompt.
          if (name === 'AbortError' || name === 'NotSupportedError') return
          setNeedsGesture(true)
        }
      )
    }
  }, [])

  // --- Re-baseline the room clock on every fresh server snapshot ---
  useEffect(() => {
    if (!Number.isFinite(serverPosition)) return
    clockRef.current = { pos: serverPosition, at: Date.now() }
    if (pendingAlignRef.current) {
      // Freshly loaded media: align as soon as metadata exists.
      alignToClock()
      return
    }
    const audio = audioRef.current
    const p = paramsRef.current
    if (!audio || !p.src || loadedRef.current.trackId !== p.trackId) return
    if (audio.readyState < 1) return
    // A genuine jump (controller seek, reconnect, big correction) snaps;
    // small drift is left to the ticker's inaudible slew.
    if (Math.abs(targetNow() - audio.currentTime) > DRIFT_SNAP_S) alignToClock()
  }, [serverPosition, trackId, isPlaying, src, alignToClock, targetNow])

  // --- Load the current track (or tear the deck down when the queue empties) ---
  useEffect(() => {
    const audio = audioRef.current
    if (!audio) return

    if (!trackId || !src) {
      loadedRef.current = {}
      pendingAlignRef.current = false
      audio.pause()
      audio.removeAttribute('src')
      audio.load()
      setPosition(0)
      setDuration(0)
      setNeedsGesture(false)
      return
    }

    if (loadedRef.current.trackId === trackId && loadedRef.current.src === src) return

    loadedRef.current = { trackId, src }
    pendingAlignRef.current = true
    try {
      audio.pause()
    } catch {
      /* ignore */
    }
    audio.src = src
    audio.preload = 'auto'
    audio.load()
    setDuration(0)
    // If metadata is already available (cached media / test doubles) align
    // immediately; otherwise loadedmetadata does it.
    alignToClock()
  }, [trackId, src, alignToClock])

  // --- Play or pause the deck to follow the shared clock ---
  useEffect(() => {
    const audio = audioRef.current
    if (!audio || !src || !trackId) return
    if (isPlaying) {
      attemptPlay()
    } else {
      audio.pause()
      audio.playbackRate = 1
      setNeedsGesture(false)
    }
  }, [isPlaying, trackId, src, attemptPlay])

  // --- Volume ---
  useEffect(() => {
    const audio = audioRef.current
    if (audio) audio.volume = effVol
  }, [effVol])

  // --- Media element events ---
  useEffect(() => {
    const audio = audioRef.current
    if (!audio) return

    const onMeta = () => {
      setDuration(Number.isFinite(audio.duration) ? audio.duration : 0)
      if (pendingAlignRef.current) alignToClock()
      if (paramsRef.current.isPlaying) attemptPlay()
    }
    const onDuration = () => setDuration(Number.isFinite(audio.duration) ? audio.duration : 0)
    const onCanPlay = () => {
      if (pendingAlignRef.current) alignToClock()
    }
    audio.addEventListener('loadedmetadata', onMeta)
    audio.addEventListener('durationchange', onDuration)
    audio.addEventListener('canplay', onCanPlay)
    return () => {
      audio.removeEventListener('loadedmetadata', onMeta)
      audio.removeEventListener('durationchange', onDuration)
      audio.removeEventListener('canplay', onCanPlay)
    }
  }, [alignToClock, attemptPlay])

  // --- Resume after the browser blocked autoplay ---
  useEffect(() => {
    if (!needsGesture || !isPlaying) return
    const resume = () => attemptPlay()
    window.addEventListener('pointerdown', resume)
    window.addEventListener('keydown', resume)
    return () => {
      window.removeEventListener('pointerdown', resume)
      window.removeEventListener('keydown', resume)
    }
  }, [needsGesture, isPlaying, attemptPlay])

  // --- Position ticker: gentle drift correction, stall-aware ---
  useEffect(() => {
    const tick = setInterval(() => {
      const audio = audioRef.current
      if (!audio) return
      const p = paramsRef.current
      if (p.src && !audio.paused) setPosition(audio.currentTime)

      if (!p.isPlaying || !p.src || audio.ended) {
        if (audio.playbackRate !== 1) audio.playbackRate = 1
        return
      }
      if (audio.paused) return
      if (audio.readyState < 3) {
        // Waiting for data: hold still until playback resumes, so we never
        // seek into an unbuffered region and trigger a rebuffer loop.
        if (audio.playbackRate !== 1) audio.playbackRate = 1
        return
      }

      const desired = targetNow()
      const diff = desired - audio.currentTime
      const adiff = Math.abs(diff)
      if (adiff <= DRIFT_TOLERANCE_S) {
        if (audio.playbackRate !== 1) audio.playbackRate = 1
      } else if (adiff <= DRIFT_SNAP_S) {
        const rate = diff > 0 ? SLEW_FAST_RATE : SLEW_SLOW_RATE
        if (audio.playbackRate !== rate) audio.playbackRate = rate
      } else {
        alignToClock()
      }
    }, TICK_INTERVAL_MS)
    return () => clearInterval(tick)
  }, [alignToClock, targetNow])

  // --- Stop everything when the player leaves the screen ---
  useEffect(() => {
    const audio = audioRef.current
    return () => {
      if (!audio) return
      audio.pause()
      audio.removeAttribute('src')
      audio.load()
      // StrictMode remounts effects in development: the load effect must
      // reload the source instead of trusting this reset cache.
      loadedRef.current = {}
      pendingAlignRef.current = false
    }
  }, [])

  const seek = useCallback((seconds: number) => {
    const audio = audioRef.current
    if (!audio) return
    const target = Math.max(0, seconds)
    try {
      audio.currentTime = target
    } catch {
      return
    }
    audio.playbackRate = 1
    clockRef.current = { pos: target, at: Date.now() }
    setPosition(target)
  }, [])

  const unlock = useCallback(() => {
    attemptPlay()
  }, [attemptPlay])

  const resync = useCallback(() => {
    alignToClock()
  }, [alignToClock])

  return { audioRef, position, duration, needsGesture, unlock, resync, seek }
}
