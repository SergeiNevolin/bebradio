package worker

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/bebradio/backend-go/internal/config"
	"github.com/bebradio/backend-go/internal/delivery/ws"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/bebradio/backend-go/internal/usecase"
	"github.com/redis/go-redis/v9"
)

// AutoAdvance is the server-side playback clock driver.
//
// Every tick it checks each session against its wall-clock timeline and
// advances a track whose time is up by calling PlaybackUsecase.Finish with
// that track's id. The tick is the ONLY trigger — playback does not depend on
// listeners being connected or reporting their own end. Media downloads are
// kicked off in the background and never block the tick. All mutations go
// through PlaybackUsecase, which serializes them per session with a Redis lock.
type AutoAdvance struct {
	room           *usecase.RoomUsecase
	stream         *usecase.StreamUsecase
	playback       *usecase.PlaybackUsecase
	media          *usecase.MediaUsecase
	radio          *usecase.RadioUsecase
	refillers      []usecase.StreamRefiller
	manager        *ws.ConnectionManager
	config         *config.Config
	rdb            *redis.Client
	log            *slog.Logger
	lastStarvedLog map[entity.SessionRef]time.Time

	lastHousekeep time.Time

	// preparing deduplicates background media downloads per session: the
	// tick may run several times while one download is in flight.
	preparingMu sync.Mutex
	preparing   map[entity.SessionRef]bool
}

const (
	starvedLogInterval    = 5 * time.Minute
	durationZeroSkipAfter = 5 * time.Minute
	// housekeepEvery throttles DB-backed work (radio refill, idle reaping)
	// that does not need the fast playback tick cadence.
	housekeepEvery = 2 * time.Second
	// mediaLoadTimeout skips a track whose audio could not be fetched in this
	// time, so one broken track cannot freeze a room forever.
	mediaLoadTimeout = 120 * time.Second
)

func NewAutoAdvance(
	room *usecase.RoomUsecase,
	playback *usecase.PlaybackUsecase,
	media *usecase.MediaUsecase,
	radio *usecase.RadioUsecase,
	manager *ws.ConnectionManager,
	config *config.Config,
	rdb *redis.Client,
	log *slog.Logger,
	extras ...any,
) *AutoAdvance {
	w := &AutoAdvance{
		room:           room,
		playback:       playback,
		media:          media,
		radio:          radio,
		manager:        manager,
		config:         config,
		rdb:            rdb,
		log:            log,
		lastStarvedLog: make(map[entity.SessionRef]time.Time),
		preparing:      make(map[entity.SessionRef]bool),
	}
	for _, extra := range extras {
		switch v := extra.(type) {
		case *usecase.StreamUsecase:
			w.stream = v
		case usecase.StreamRefiller:
			w.refillers = append(w.refillers, v)
		case []usecase.StreamRefiller:
			w.refillers = append(w.refillers, v...)
		}
	}
	return w
}

func (w *AutoAdvance) Run(ctx context.Context) {
	interval := time.Duration(w.config.AutoAdvanceInterval * float64(time.Second))
	if interval <= 0 {
		interval = 500 * time.Millisecond
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	w.log.Info("auto-advance worker started", "interval", interval.String())
	for {
		select {
		case <-ctx.Done():
			w.log.Info("auto-advance worker stopped")
			return
		case <-ticker.C:
			w.tick(ctx)
		}
	}
}

func (w *AutoAdvance) tick(ctx context.Context) {
	housekeeping := w.lastHousekeep.IsZero() || time.Since(w.lastHousekeep) >= housekeepEvery
	if housekeeping {
		w.lastHousekeep = time.Now()
	}
	seen := make(map[entity.SessionRef]bool)
	for _, pattern := range []string{"session:*:*:state", "session:*:*:queue", "session:*:*:feature:mashup-radio"} {
		iter := w.rdb.Scan(ctx, 0, pattern, 100).Iterator()
		for iter.Next(ctx) {
			ref, _, ok := redisc.SessionRefFromKey(iter.Val())
			if !ok || seen[ref] {
				continue
			}
			seen[ref] = true
			if ref.IsStream() {
				w.processStreamTick(ctx, ref, housekeeping)
			} else {
				w.processRoomTick(ctx, ref, housekeeping)
			}
		}
	}
}

// processRoom is kept as a single-call entry point (tests, manual triggers)
// that always runs the housekeeping part too.
func (w *AutoAdvance) processRoom(ctx context.Context, ref entity.SessionRef) {
	w.processRoomTick(ctx, ref, true)
}

func (w *AutoAdvance) processRoomTick(ctx context.Context, ref entity.SessionRef, housekeeping bool) {
	ps, _ := redisc.GetPlayback(ctx, w.rdb, ref)
	if ps == nil {
		return
	}
	tracks, _ := redisc.GetQueue(ctx, w.rdb, ref)
	if len(tracks) == 0 {
		if housekeeping {
			if count, _ := redisc.GetPresenceCount(ctx, w.rdb, ref); count == 0 {
				w.reapIfIdle(ctx, ref)
			} else {
				redisc.ClearIdleSince(ctx, w.rdb, ref.ID)
			}
		}
		return
	}
	// The playback timeline is authoritative and keeps running even when no
	// listener is connected: a finished track advances, the next one is
	// downloaded in advance. A room with a queue can never be reaped.
	if housekeeping {
		redisc.ClearIdleSince(ctx, w.rdb, ref.ID)
	}

	// Invalid index: let the playback layer heal it (Activate resets to 0).
	if ps.CurrentIndex < 0 || ps.CurrentIndex >= len(tracks) {
		if w.playback.Activate(ctx, ref) {
			w.notifySessionChanged(ctx, ref)
		}
		return
	}
	cur := tracks[ps.CurrentIndex]

	// The audio of the current track is not downloaded yet. Hold the clock
	// until it is; this is what keeps a freshly added track from starting in
	// the middle (the old code let the room clock run while the URL was still
	// empty, so playback began at whatever second the download took).
	if !cur.Playable() {
		held := w.playback.Hold(ctx, ref)
		if w.playback.SkipIfStillLoading(ctx, ref, mediaLoadTimeout) {
			w.notifySessionChanged(ctx, ref)
			w.kickMedia(ctx, ref)
			return
		}
		if held {
			w.notifySessionChanged(ctx, ref)
		}
		w.kickMedia(ctx, ref)
		return
	}

	now := time.Now()
	advanced := false
	activated := false
	if !ps.IsPlaying {
		// Loaded and stopped (the load finished, or the state is from an
		// older version): start the clock at the beginning of the track.
		activated = w.playback.Activate(ctx, ref)
	} else if cur.Duration > 0 {
		if ps.Elapsed(now) >= float64(cur.Duration)+w.config.AutoAdvanceGrace {
			// The server clock is the only trigger. Validated by the current
			// track id: if a vote or the controller advanced the room first,
			// this tick is a harmless no-op.
			advanced = w.playback.Finish(ctx, ref, cur.ID, "tick")
		}
	} else if !ps.CurrentStartedAt.IsZero() && now.Sub(ps.CurrentStartedAt) > durationZeroSkipAfter {
		advanced = w.playback.Finish(ctx, ref, cur.ID, "tick")
	}

	if advanced || activated {
		w.notifySessionChanged(ctx, ref)
	}

	// Keep the next track warm so a transition does not wait for a download.
	if w.hasPendingMedia(tracks, ps.CurrentIndex) {
		w.kickMedia(ctx, ref)
	}

	if housekeeping && len(tracks) <= w.config.RadioRefillAt {
		// Auto-radio refill stays presence-gated (don't hit the provider for
		// rooms nobody is in); the playback timeline itself never depends on
		// listeners.
		if count, _ := redisc.GetPresenceCount(ctx, w.rdb, ref); count > 0 {
			if rm, err := w.room.GetOrLoadRoom(ctx, ref.ID); err == nil {
				if w.radio.NeedsRefill(ctx, ref.ID, rm.AutoRadio) {
					go w.backgroundRefill(ctx, rm, ref.ID)
				}
			}
		}
	}
}

func (w *AutoAdvance) hasPendingMedia(tracks []*entity.Track, current int) bool {
	for _, idx := range []int{current, current + 1} {
		if idx < 0 || idx >= len(tracks) {
			continue
		}
		t := tracks[idx]
		if !entity.IsLibrarySource(t.Source) && t.MediaID != "" && t.URL == "" {
			return true
		}
	}
	return false
}

// kickMedia starts a background download of the current/next pending track if
// one is not already in flight. It never blocks the caller.
func (w *AutoAdvance) kickMedia(ctx context.Context, ref entity.SessionRef) {
	w.preparingMu.Lock()
	if w.preparing[ref] {
		w.preparingMu.Unlock()
		return
	}
	w.preparing[ref] = true
	w.preparingMu.Unlock()

	go func() {
		defer func() {
			w.preparingMu.Lock()
			delete(w.preparing, ref)
			w.preparingMu.Unlock()
		}()
		// A fresh context: the request that triggered this goroutine may be
		// gone, while the download should still finish.
		bg, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		changed := w.media.EnsureRoomMedia(bg, ref)
		if !changed {
			return
		}
		// The URL is now stamped; if the current track was held, start its
		// clock at 0 so every listener joins on the same beat.
		w.playback.Activate(bg, ref)
		w.notifySessionChanged(bg, ref)
	}()
}

// notifySessionChanged persists the queue and broadcasts the fresh snapshot.
func (w *AutoAdvance) notifySessionChanged(ctx context.Context, ref entity.SessionRef) {
	if ref.IsStream() {
		if w.stream == nil {
			return
		}
		st, err := w.stream.GetOrLoadStream(ctx, ref.ID)
		if err != nil {
			return
		}
		if err := w.stream.SaveTracks(ctx, st); err != nil {
			w.log.Error("save stream tracks failed", "session", ref.String(), "error", err)
		}
		w.manager.Broadcast(ref, w.stream.BuildToDict(ctx, st))
		return
	}
	rm, err := w.room.GetOrLoadRoom(ctx, ref.ID)
	if err != nil {
		return
	}
	if err := w.room.SaveTracks(ctx, rm); err != nil {
		w.log.Error("save tracks failed", "session", ref.String(), "error", err)
	}
	w.manager.Broadcast(ref, redisc.BuildToDict(ctx, w.rdb, rm))
}

func (w *AutoAdvance) idleTTL() time.Duration {
	if w.config.RoomIdleHours > 0 {
		return time.Duration(w.config.RoomIdleHours) * time.Hour
	}
	return 24 * time.Hour
}

func (w *AutoAdvance) reapIfIdle(ctx context.Context, ref entity.SessionRef) bool {
	if qlen, _ := redisc.GetQueueLen(ctx, w.rdb, ref); qlen > 0 {
		redisc.ClearIdleSince(ctx, w.rdb, ref.ID)
		return false
	}
	if ps, _ := redisc.GetPlayback(ctx, w.rdb, ref); ps != nil && ps.IsPlaying {
		redisc.ClearIdleSince(ctx, w.rdb, ref.ID)
		return false
	}
	since, ok := redisc.GetIdleSince(ctx, w.rdb, ref.ID)
	if !ok {
		redisc.SetIdleSince(ctx, w.rdb, ref.ID, time.Now())
		return false
	}
	if time.Since(since) < w.idleTTL() {
		return false
	}
	if _, err := w.room.GetOrLoadRoom(ctx, ref.ID); err != nil {
		return false
	}
	if err := redisc.DeleteSession(ctx, w.rdb, ref); err != nil {
		w.log.Error("reap idle room failed", "session", ref.String(), "error", err)
		return false
	}
	w.log.Info("reaped idle room from redis", "session", ref.String())
	return true
}

func (w *AutoAdvance) processStream(ctx context.Context, ref entity.SessionRef) {
	w.processStreamTick(ctx, ref, true)
}

func (w *AutoAdvance) processStreamTick(ctx context.Context, ref entity.SessionRef, housekeeping bool) {
	if w.stream == nil {
		return
	}
	st, err := w.stream.GetOrLoadStream(ctx, ref.ID)
	if err != nil {
		return
	}
	ref = st.Ref()

	ps, _ := redisc.GetPlayback(ctx, w.rdb, ref)
	tracks, _ := redisc.GetQueue(ctx, w.rdb, ref)
	var track *entity.Track
	if ps != nil && ps.CurrentIndex >= 0 && ps.CurrentIndex < len(tracks) {
		track = tracks[ps.CurrentIndex]
	}

	if track == nil {
		// A crashed worker may leave the single-flight flag behind; clear it
		// once there is nothing to playback so a refill can run.
		if ps != nil && ps.RadioFilling {
			w.log.Warn("stream stuck in filling state, resetting", "session", ref.String())
			redisc.ClearRadioFilling(ctx, w.rdb, ref)
		}
		if !housekeeping {
			return
		}
		added := false
		attempted := false
		for _, refiller := range w.refillers {
			if !refiller.Needs(ctx, ref) {
				continue
			}
			attempted = true
			picks, err := refiller.Refill(ctx, ref)
			if err != nil {
				w.log.Error("stream refill failed", "session", ref.String(), "refiller", refiller.Key(), "error", err)
				continue
			}
			for _, t := range picks {
				if ok, _ := redisc.AppendFreshTrack(ctx, w.rdb, ref, t); ok {
					added = true
				}
			}
		}
		if added {
			w.playback.SyncAfterEnqueue(ctx, ref)
			if err := w.stream.SaveTracks(ctx, st); err != nil {
				w.log.Error("save stream tracks failed", "session", ref.String(), "error", err)
			}
			w.manager.Broadcast(ref, w.stream.BuildToDict(ctx, st))
		} else if attempted {
			w.logStarvedThrottled(ref)
		}
		return
	}
	if ps == nil {
		return
	}

	if !track.Playable() {
		held := w.playback.Hold(ctx, ref)
		if w.playback.SkipIfStillLoading(ctx, ref, mediaLoadTimeout) {
			w.notifySessionChanged(ctx, ref)
			w.kickMedia(ctx, ref)
			return
		}
		if held {
			w.notifySessionChanged(ctx, ref)
		}
		w.kickMedia(ctx, ref)
		return
	}

	now := time.Now()
	advanced := false
	activated := false
	if !ps.IsPlaying {
		activated = w.playback.Activate(ctx, ref)
	} else if track.Duration > 0 {
		if ps.Elapsed(now) >= float64(track.Duration)+w.config.AutoAdvanceGrace {
			advanced = w.playback.Finish(ctx, ref, track.ID, "tick")
		}
	} else if !ps.CurrentStartedAt.IsZero() && now.Sub(ps.CurrentStartedAt) > durationZeroSkipAfter {
		advanced = w.playback.Finish(ctx, ref, track.ID, "tick")
	}

	if advanced || activated {
		w.notifySessionChanged(ctx, ref)
	}
	if w.hasPendingMedia(tracks, ps.CurrentIndex) {
		w.kickMedia(ctx, ref)
	}

	if housekeeping {
		for _, refiller := range w.refillers {
			if refiller.Needs(ctx, ref) {
				go w.backgroundStreamRefill(ctx, st, refiller)
			}
		}
	}
}

func (w *AutoAdvance) logStarvedThrottled(ref entity.SessionRef) {
	if last, ok := w.lastStarvedLog[ref]; ok && time.Since(last) < starvedLogInterval {
		return
	}
	w.lastStarvedLog[ref] = time.Now()
	w.log.Warn("stream starved: empty queue and no ready tracks match (check library and stream filter)", "session", ref.String())
}

func (w *AutoAdvance) backgroundStreamRefill(ctx context.Context, st *entity.Stream, refiller usecase.StreamRefiller) {
	ref := st.Ref()
	picks, err := refiller.Refill(ctx, ref)
	if err != nil {
		w.log.Error("stream refill failed", "session", ref.String(), "refiller", refiller.Key(), "error", err)
		return
	}
	appended := 0
	for _, t := range picks {
		if ok, _ := redisc.AppendFreshTrack(ctx, w.rdb, ref, t); ok {
			appended++
		}
	}
	if appended > 0 {
		w.playback.SyncAfterEnqueue(ctx, ref)
		if err := w.stream.SaveTracks(ctx, st); err != nil {
			w.log.Error("save tracks after stream refill failed", "session", ref.String(), "error", err)
		}
		w.manager.Broadcast(ref, w.stream.BuildToDict(ctx, st))
	}
}

func (w *AutoAdvance) backgroundRefill(ctx context.Context, rm *entity.Room, roomID string) {
	w.manager.Broadcast(rm.Ref(), redisc.BuildToDict(ctx, w.rdb, rm))
	tracks, err := w.radio.Refill(ctx, roomID)
	if err != nil {
		w.log.Error("radio refill failed", "room_id", roomID, "error", err)
		return
	}
	appended := 0
	for _, t := range tracks {
		if ok, _ := redisc.AppendFreshTrack(ctx, w.rdb, roomID, t); ok {
			appended++
		}
	}
	if appended > 0 {
		w.playback.SyncAfterEnqueue(ctx, roomID)
		if err := w.room.SaveTracks(ctx, rm); err != nil {
			w.log.Error("save tracks after refill failed", "room_id", roomID, "error", err)
		}
	}
	w.manager.Broadcast(rm.Ref(), redisc.BuildToDict(ctx, w.rdb, rm))
}
