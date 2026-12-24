package usecase

import (
	"context"
	"log/slog"
	"time"

	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/redis/go-redis/v9"
)

// PlaybackUsecase is the single owner of playback-state transitions. Every
// read-modify-write (advance, seek, vote, media activation) runs under the
// per-session Redis lock, so concurrent events from many WebSocket handlers,
// the auto-advance worker and HTTP requests can never interleave and skip or
// rewind a track twice.
//
// Rules that make the timeline predictable:
//   - IsPlaying is true only while the shared wall-clock is running.
//   - A track without an audio URL holds the clock at 0 (LoadingSince marks
//     when that wait started) until the media worker stamps the URL.
//   - The server clock is the only thing that finishes a track: the worker
//     tick calls Finish, and clients never report timing or advance the queue.
//   - Track changes from votes/controllers are validated by the id of the
//     track they refer to, so a duplicate or late command is a no-op and can
//     never skip the next track.
type PlaybackUsecase struct {
	rdb *redis.Client
	log *slog.Logger
}

func NewPlaybackUsecase(rdb *redis.Client, loggers ...*slog.Logger) *PlaybackUsecase {
	var log *slog.Logger
	if len(loggers) > 0 {
		log = loggers[0]
	}
	return &PlaybackUsecase{rdb: rdb, log: log}
}

const (
	// advanceDedupWindow protects only unqualified legacy "next" commands
	// (no track_id) from double-click / old cached clients. Validated
	// transitions (Finish, SkipCurrent, votes) are idempotent by track id and
	// do not use it.
	advanceDedupWindow = 1.0
	// endTolerance accepts a finish hint slightly before the reported
	// duration: provider durations are rounded and real files can be shorter.
	endTolerance = 3.0
	// lockTTL bounds how long a crashed process can block a session. Every
	// locked section is pure Redis I/O and takes milliseconds.
	lockTTL = 3 * time.Second
)

// withLock runs fn while holding the session playback lock.
func (uc *PlaybackUsecase) withLock(ctx context.Context, session any, fn func() bool) bool {
	unlock, ok := redisc.AcquireSessionLock(ctx, uc.rdb, session, lockTTL, lockTTL)
	if !ok {
		return false
	}
	defer unlock()
	return fn()
}

func (uc *PlaybackUsecase) logAdvance(session any, reason string, finished, next *entity.Track) {
	if uc.log == nil {
		return
	}
	nextID := ""
	if next != nil {
		nextID = next.ID
	}
	uc.log.Info("playback advanced",
		"session", redisc.AsRef(session).String(),
		"reason", reason,
		"from", finished.ID,
		"to", nextID)
}

// GoNext advances the queue, removing the current track. Unqualified commands
// (no track id) are deduplicated within advanceDedupWindow. It is used for a
// controller's "next" without an id; votes, the worker and clients use the
// validated variants below.
func (uc *PlaybackUsecase) GoNext(ctx context.Context, session any) bool {
	return uc.goNext(ctx, session, "next", "", false, false, false)
}

// ForceNext advances bypassing the duplicate-suppression window.
func (uc *PlaybackUsecase) ForceNext(ctx context.Context, session any) bool {
	return uc.goNext(ctx, session, "force-next", "", false, false, true)
}

// Finish is the idempotent "the current track is over" transition. It is
// called both by the worker tick (reason "tick") and by a listener whose audio
// element actually ended (reason "ended"). The track id must still be the
// current one, the clock must be running and the room clock must be near the
// end of that track. The worker tick is its only caller; the validation makes
// a concurrent vote or controller skip win exactly once (the ticking Finish
// then becomes a no-op).
func (uc *PlaybackUsecase) Finish(ctx context.Context, session any, trackID, reason string) bool {
	if trackID == "" {
		return false
	}
	if reason == "" {
		reason = "tick"
	}
	return uc.goNext(ctx, session, reason, trackID, true, true, true)
}

// SkipCurrent explicitly skips the track with the given id (controller "next"
// with a track id, or a successful skip vote). Unlike Finish it does not
// require the clock to be near the end, but it still only acts on that exact
// track: if the room already moved on, the request is ignored.
func (uc *PlaybackUsecase) SkipCurrent(ctx context.Context, session any, trackID, reason string) bool {
	if trackID == "" {
		return false
	}
	if reason == "" {
		reason = "skip"
	}
	return uc.goNext(ctx, session, reason, trackID, false, false, true)
}

func (uc *PlaybackUsecase) goNext(ctx context.Context, session any, reason, expectTrackID string, requirePlaying, nearEnd, bypassDedup bool) bool {
	return uc.withLock(ctx, session, func() bool {
		ps, err := redisc.GetPlayback(ctx, uc.rdb, session)
		if err != nil || ps == nil {
			return false
		}
		tracks, err := redisc.GetQueue(ctx, uc.rdb, session)
		if err != nil || len(tracks) == 0 {
			return false
		}
		now := time.Now()
		if expectTrackID != "" {
			if ps.CurrentIndex < 0 || ps.CurrentIndex >= len(tracks) || tracks[ps.CurrentIndex].ID != expectTrackID {
				return false
			}
			if requirePlaying && !ps.IsPlaying {
				return false
			}
			if nearEnd {
				if d := tracks[ps.CurrentIndex].Duration; d > 0 && ps.Elapsed(now) < float64(d)-endTolerance {
					return false
				}
			}
		}
		if !bypassDedup && now.Sub(ps.LastAdvanceAt).Seconds() < advanceDedupWindow {
			return false
		}
		return uc.advanceLocked(ctx, session, ps, tracks, now, reason)
	})
}

// advanceLocked performs the actual transition. Caller must hold the session
// lock and pass the just-read state/queue.
func (uc *PlaybackUsecase) advanceLocked(ctx context.Context, session any, ps *redisc.PlaybackState, tracks []*entity.Track, now time.Time, reason string) bool {
	idx := clamp(ps.CurrentIndex, 0, len(tracks)-1)
	finished := tracks[idx]
	if finished.SourceURL != "" {
		ps.RadioSeedURL = finished.SourceURL
	}

	redisc.RemoveAt(ctx, uc.rdb, session, idx)

	// Per-track ephemeral state dies with the track:
	// - its votes must not leak onto a re-added track with the same ID
	// - skip votes were cast against this track, not the next one
	redisc.DelVote(ctx, uc.rdb, session, finished.ID)
	redisc.ResetSkipVotes(ctx, uc.rdb, session)

	// The finished track must never be recommended by radio again.
	if finished.MediaID != "" {
		redisc.AddRadioSeen(ctx, uc.rdb, session, finished.MediaID)
	}

	newTracks, _ := redisc.GetQueue(ctx, uc.rdb, session)
	newLen := len(newTracks)
	newIdx := idx
	if newIdx >= newLen {
		newIdx = newLen - 1
	}
	if newIdx < 0 {
		newIdx = 0
	}

	// The new current track always starts with a clean slate.
	if newLen > 0 {
		redisc.DelVote(ctx, uc.rdb, session, newTracks[newIdx].ID)
	}

	ps.CurrentIndex = newIdx
	ps.Position = 0
	ps.LastAdvanceAt = now
	ps.LastSyncAt = now
	ps.CurrentStartedAt = now
	ps.LoadingSince = time.Time{}
	if newLen == 0 {
		ps.IsPlaying = false
	} else {
		// The shared clock starts only when the new track has audio ready.
		// An uncached track is held at 0 until the media worker stamps its URL
		// (see Activate), so nobody joins a track in the middle.
		next := newTracks[newIdx]
		ps.IsPlaying = next.Playable()
		if !ps.IsPlaying {
			ps.LoadingSince = now
		}
	}

	redisc.SetPlayback(ctx, uc.rdb, session, ps)
	var next *entity.Track
	if newLen > 0 {
		next = newTracks[newIdx]
	}
	uc.logAdvance(session, reason, finished, next)
	return true
}

func (uc *PlaybackUsecase) GoPrev(ctx context.Context, session any) bool {
	return uc.withLock(ctx, session, func() bool {
		ps, _ := redisc.GetPlayback(ctx, uc.rdb, session)
		if ps == nil {
			return false
		}
		tracks, _ := redisc.GetQueue(ctx, uc.rdb, session)
		if len(tracks) == 0 || ps.CurrentIndex <= 0 || ps.CurrentIndex >= len(tracks) {
			return false
		}
		now := time.Now()
		ps.CurrentIndex--
		ps.Position = 0
		ps.LoadingSince = time.Time{}
		ps.IsPlaying = tracks[ps.CurrentIndex].Playable()
		if !ps.IsPlaying {
			ps.LoadingSince = now
		}
		ps.LastSyncAt = now
		ps.CurrentStartedAt = now
		ps.LastAdvanceAt = now
		redisc.ResetSkipVotes(ctx, uc.rdb, session)
		redisc.DelVote(ctx, uc.rdb, session, tracks[ps.CurrentIndex].ID)
		redisc.SetPlayback(ctx, uc.rdb, session, ps)
		return true
	})
}

func (uc *PlaybackUsecase) JumpTo(ctx context.Context, session any, index int) bool {
	return uc.withLock(ctx, session, func() bool {
		tracks, _ := redisc.GetQueue(ctx, uc.rdb, session)
		if index < 0 || index >= len(tracks) {
			return false
		}
		ps, _ := redisc.GetPlayback(ctx, uc.rdb, session)
		if ps == nil {
			return false
		}
		now := time.Now()
		switched := ps.CurrentIndex != index
		ps.CurrentIndex = index
		ps.Position = 0
		ps.LoadingSince = time.Time{}
		ps.IsPlaying = tracks[index].Playable()
		if !ps.IsPlaying {
			ps.LoadingSince = now
		}
		ps.LastSyncAt = now
		ps.CurrentStartedAt = now
		ps.LastAdvanceAt = now
		if switched {
			redisc.ResetSkipVotes(ctx, uc.rdb, session)
			redisc.DelVote(ctx, uc.rdb, session, tracks[index].ID)
		}
		redisc.SetPlayback(ctx, uc.rdb, session, ps)
		return true
	})
}

// Activate starts the clock at position 0 for the current track once its audio
// is ready (URL stamped). It is the only way to leave the held/loading state;
// idempotent: returns false when nothing changed.
func (uc *PlaybackUsecase) Activate(ctx context.Context, session any) bool {
	return uc.withLock(ctx, session, func() bool {
		ps, err := redisc.GetPlayback(ctx, uc.rdb, session)
		if err != nil || ps == nil || ps.IsPlaying {
			return false
		}
		tracks, err := redisc.GetQueue(ctx, uc.rdb, session)
		if err != nil || len(tracks) == 0 {
			return false
		}
		idx := ps.CurrentIndex
		if idx < 0 || idx >= len(tracks) {
			idx = 0
		}
		if !tracks[idx].Playable() {
			return false
		}
		now := time.Now()
		ps.CurrentIndex = idx
		ps.IsPlaying = true
		ps.Position = 0
		ps.LastSyncAt = now
		ps.CurrentStartedAt = now
		ps.LoadingSince = time.Time{}
		redisc.SetPlayback(ctx, uc.rdb, session, ps)
		return true
	})
}

// Hold stops the clock for a current track whose audio is not ready yet.
// Called for legacy states that were already "playing" with an empty URL
// (or when a stale URL disappeared). The track restarts from 0 once loaded.
func (uc *PlaybackUsecase) Hold(ctx context.Context, session any) bool {
	return uc.withLock(ctx, session, func() bool {
		ps, _ := redisc.GetPlayback(ctx, uc.rdb, session)
		if ps == nil || !ps.IsPlaying {
			return false
		}
		tracks, _ := redisc.GetQueue(ctx, uc.rdb, session)
		if ps.CurrentIndex < 0 || ps.CurrentIndex >= len(tracks) {
			return false
		}
		if tracks[ps.CurrentIndex].Playable() {
			return false
		}
		now := time.Now()
		ps.IsPlaying = false
		ps.Position = 0
		ps.LastSyncAt = now
		ps.CurrentStartedAt = now
		ps.LoadingSince = now
		redisc.SetPlayback(ctx, uc.rdb, session, ps)
		return true
	})
}

// SkipIfStillLoading advances past a track that has been waiting for its
// audio for longer than timeout (download failed / provider unavailable), so
// a single broken track can never freeze the room forever. The wait is
// measured only by LoadingSince, which is reset whenever a track becomes
// current or is freshly enqueued into a stopped room.
func (uc *PlaybackUsecase) SkipIfStillLoading(ctx context.Context, session any, timeout time.Duration) bool {
	return uc.withLock(ctx, session, func() bool {
		ps, _ := redisc.GetPlayback(ctx, uc.rdb, session)
		if ps == nil || ps.IsPlaying {
			return false
		}
		tracks, _ := redisc.GetQueue(ctx, uc.rdb, session)
		if ps.CurrentIndex < 0 || ps.CurrentIndex >= len(tracks) {
			return false
		}
		if tracks[ps.CurrentIndex].Playable() {
			return false
		}
		now := time.Now()
		if ps.LoadingSince.IsZero() {
			// Legacy held state without a marker: start its timer now.
			ps.LoadingSince = now
			ps.CurrentStartedAt = now
			redisc.SetPlayback(ctx, uc.rdb, session, ps)
			return false
		}
		if now.Sub(ps.LoadingSince) < timeout {
			return false
		}
		return uc.advanceLocked(ctx, session, ps, tracks, now, "loading-timeout")
	})
}

// SyncAfterEnqueue is called after tracks were appended to the queue. It
// starts a stopped clock when the current track is playable (e.g. the first
// track of an empty room, or after radio refilled an empty queue), or resets
// the loading wait when the current track still has no audio URL. It also
// keeps the radio seed pointing at the newest provider URL. Returns true if
// state changed.
func (uc *PlaybackUsecase) SyncAfterEnqueue(ctx context.Context, session any) bool {
	return uc.withLock(ctx, session, func() bool {
		ps, _ := redisc.GetPlayback(ctx, uc.rdb, session)
		tracks, _ := redisc.GetQueue(ctx, uc.rdb, session)
		if len(tracks) == 0 {
			return false
		}
		if ps == nil {
			ps = &redisc.PlaybackState{}
		}
		now := time.Now()
		changed := false
		if ps.CurrentIndex < 0 || ps.CurrentIndex >= len(tracks) {
			ps.CurrentIndex = 0
			ps.Position = 0
			changed = true
		}
		if seed := tracks[len(tracks)-1].SourceURL; seed != "" && ps.RadioSeedURL != seed {
			ps.RadioSeedURL = seed
			changed = true
		}
		if !ps.IsPlaying {
			// The clock is stopped, so the freshly queued track will either be
			// playable now or start loading. In both cases reset all anchors to
			// NOW: a new track must never inherit the timestamp of a track that
			// finished long ago (that made the worker treat a fresh track as a
			// stuck download and drop it within one tick).
			ps.Position = 0
			ps.LastSyncAt = now
			ps.CurrentStartedAt = now
			ps.IsPlaying = tracks[ps.CurrentIndex].Playable()
			ps.LoadingSince = time.Time{}
			if !ps.IsPlaying {
				ps.LoadingSince = now
			}
			changed = true
		}
		if changed {
			redisc.SetPlayback(ctx, uc.rdb, session, ps)
		}
		return changed
	})
}

// RegisterVote records a user's vote (1 = like, -1 = dislike, else retract)
// with set semantics, idempotent per user.
//
// Invariants (votes exist only for the current track):
//   - votes for tracks absent from the queue are ignored: they come from
//     stale clients and previously caused leaked entries plus phantom
//     auto-skips of the new current track;
//   - dislike auto-skip fires only when the voted track IS the current one:
//     votes on queued tracks must never skip whatever is playing;
//   - returns true if the vote triggered an auto-skip.
//
// The vote and the possible skip happen under one session lock, so a
// concurrent advance cannot make the skip land on the *next* track.
func (uc *PlaybackUsecase) RegisterVote(ctx context.Context, session any, userID, trackID string, vote int) bool {
	if userID == "" || trackID == "" {
		return false
	}
	return uc.withLock(ctx, session, func() bool {
		tracks, _ := redisc.GetQueue(ctx, uc.rdb, session)
		inQueue := false
		for _, t := range tracks {
			if t.ID == trackID {
				inQueue = true
				break
			}
		}
		if !inQueue {
			return false
		}

		votes, _ := redisc.GetVotes(ctx, uc.rdb, session)
		ve, ok := votes[trackID]
		if !ok {
			ve = &redisc.VoteEntry{}
		}
		ve.ApplyVote(userID, vote)
		redisc.SetVote(ctx, uc.rdb, session, trackID, ve)

		if vote != -1 {
			return false
		}
		ps, _ := redisc.GetPlayback(ctx, uc.rdb, session)
		if ps == nil || ps.CurrentIndex < 0 || ps.CurrentIndex >= len(tracks) {
			return false
		}
		if tracks[ps.CurrentIndex].ID != trackID {
			return false
		}
		if ve.DislikeCount() <= ve.LikeCount() {
			return false
		}
		return uc.advanceLocked(ctx, session, ps, tracks, time.Now(), "vote")
	})
}

func (uc *PlaybackUsecase) SeekTo(ctx context.Context, session any, position float64) {
	if position < 0 {
		position = 0
	}
	uc.withLock(ctx, session, func() bool {
		ps, _ := redisc.GetPlayback(ctx, uc.rdb, session)
		if ps == nil {
			return false
		}
		ps.Position = position
		ps.LastSyncAt = time.Now()
		redisc.SetPlayback(ctx, uc.rdb, session, ps)
		return true
	})
}

func clamp(val, minVal, maxVal int) int {
	if val < minVal {
		return minVal
	}
	if val > maxVal {
		return maxVal
	}
	return val
}
