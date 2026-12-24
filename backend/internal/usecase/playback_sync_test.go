package usecase

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/domain/repository"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/redis/go-redis/v9"
)

func newPlaybackTestRedis(t *testing.T) (*miniredis.Miniredis, *redis.Client) {
	t.Helper()
	mr := miniredis.RunT(t)
	return mr, redis.NewClient(&redis.Options{Addr: mr.Addr()})
}

// Many clients (or handlers + worker) may send "next" at the same instant.
// Exactly one transition must win; the state used to be a non-atomic
// read-modify-write, so concurrent callers could pass the dedup check together
// and skip the freshly started next track.
func TestConcurrentGoNextAdvancesOnce(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "RACE"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{
		{ID: "t1", URL: "/api/music/t1"},
		{ID: "t2", URL: "/api/music/t2"},
		{ID: "t3", URL: "/api/music/t3"},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true})

	var wg sync.WaitGroup
	var changed atomic.Int32
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if uc.GoNext(ctx, roomID) {
				changed.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := changed.Load(); got != 1 {
		t.Fatalf("expected exactly one successful advance, got %d", got)
	}
	q, _ := redisc.GetQueue(ctx, rdb, roomID)
	if len(q) != 2 || q[0].ID != "t2" {
		t.Fatalf("expected queue [t2 t3], got %+v", q)
	}
	ps, _ := redisc.GetPlayback(ctx, rdb, roomID)
	if ps.CurrentIndex != 0 || !ps.IsPlaying {
		t.Fatalf("expected t2 current and playing, got %+v", ps)
	}
}

// A freshly queued external track has no audio URL yet. The shared clock must
// stay stopped at 0 until the audio is ready, then start from the beginning —
// not from however long the download took.
func TestLoadingTrackHoldsClockThenStartsAtZero(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "LOAD"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{
		{ID: "z1", Source: entity.TrackSourceZvuk, MediaID: "m1", Duration: 200, SourceURL: "https://zvuk.com/track/1"},
		{ID: "z2", Source: entity.TrackSourceZvuk, MediaID: "m2", Duration: 200, URL: "/api/music/m2"},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{CurrentIndex: 0})

	uc.SyncAfterEnqueue(ctx, roomID)
	ps, _ := redisc.GetPlayback(ctx, rdb, roomID)
	if ps.IsPlaying {
		t.Fatal("clock must not run while the current track has no audio URL")
	}
	if ps.Position != 0 {
		t.Fatalf("expected position 0 while loading, got %v", ps.Position)
	}

	// Pretend the download took a while: the loading timestamp is older.
	redisc.SetPlaybackField(ctx, rdb, roomID, "loading_since", time.Now().Add(-30*time.Second).Format(time.RFC3339Nano))

	// Media cache stamps the URL on the current track.
	q, _ := redisc.GetQueue(ctx, rdb, roomID)
	q[0].URL = "/api/music/m1"
	redisc.SetQueueAt(ctx, rdb, roomID, 0, q[0])

	if !uc.Activate(ctx, roomID) {
		t.Fatal("expected Activate to start the loaded track")
	}
	ps, _ = redisc.GetPlayback(ctx, rdb, roomID)
	if !ps.IsPlaying {
		t.Fatal("expected playing after the audio became ready")
	}
	if elapsed := ps.Elapsed(time.Now()); elapsed > 1 {
		t.Fatalf("track must start from 0, not from the download duration; elapsed=%v", elapsed)
	}
}

// GoNext to a track whose audio is not downloaded yet holds the clock until
// Activate is called, instead of running the clock on empty audio.
func TestGoNextToUnloadedTrackHoldsUntilActivate(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "NEXTLOAD"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{
		{ID: "t1", URL: "/api/music/t1", Duration: 100},
		{ID: "t2", Source: entity.TrackSourceZvuk, MediaID: "m2", Duration: 100},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true})

	if !uc.GoNext(ctx, roomID) {
		t.Fatal("expected GoNext to switch to t2")
	}
	ps, _ := redisc.GetPlayback(ctx, rdb, roomID)
	if ps.IsPlaying {
		t.Fatal("clock must be held for the unloaded t2")
	}
	// Loading for too long must eventually skip the broken track.
	if uc.SkipIfStillLoading(ctx, roomID, time.Minute) {
		t.Fatal("must not skip before the loading timeout")
	}
	redisc.SetPlaybackField(ctx, rdb, roomID, "loading_since", time.Now().Add(-2*time.Minute).Format(time.RFC3339Nano))
	if !uc.SkipIfStillLoading(ctx, roomID, time.Minute) {
		t.Fatal("expected a track stuck loading to be skipped")
	}
	q, _ := redisc.GetQueue(ctx, rdb, roomID)
	if len(q) != 0 {
		t.Fatalf("expected empty queue after skipping the broken track, got %+v", q)
	}
}

// A stopped clock with a playable current track self-heals on enqueue and
// RadioSeedURL follows the newest provider URL.
func TestSyncAfterEnqueueStartsPlayableTrack(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "SYNC"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{{ID: "t1", URL: "/api/music/t1", SourceURL: "https://youtube.com/watch?v=1"}}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{})
	if !uc.SyncAfterEnqueue(ctx, roomID) {
		t.Fatal("expected state change")
	}
	ps, _ := redisc.GetPlayback(ctx, rdb, roomID)
	if !ps.IsPlaying || ps.Position != 0 || ps.RadioSeedURL != "https://youtube.com/watch?v=1" {
		t.Fatalf("unexpected state after enqueue: %+v", ps)
	}
}

// Cancelling a vote-triggered skip must not leak onto the next track: the
// vote and skip are one locked operation.
func TestRegisterVoteSkipIsAtomicWithAdvance(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "VOTE"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{
		{ID: "t1", URL: "/api/music/t1"},
		{ID: "t2", URL: "/api/music/t2"},
		{ID: "t3", URL: "/api/music/t3"},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true})

	if !uc.RegisterVote(ctx, roomID, "u1", "t1", -1) {
		t.Fatal("expected dislike of current track to skip it")
	}
	// A stale vote from another client for the already-finished track must
	// neither be recorded nor skip t2.
	if uc.RegisterVote(ctx, roomID, "u2", "t1", -1) {
		t.Fatal("stale vote for removed track must not skip the new current track")
	}
	q, _ := redisc.GetQueue(ctx, rdb, roomID)
	if len(q) != 2 || q[0].ID != "t2" {
		t.Fatalf("expected queue [t2 t3], got %+v", q)
	}
}

// While Ensure() is downloading, the queue can change (the current track is
// skipped, so the pending "next" track moves to index 0). The URL must still
// be stamped onto the same track by ID — the old index-based write missed it
// and the track stayed silent until another ensure round.
func TestEnsureRoomMediaStampsByIdAfterIndexShift(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "SHIFT"

	tracks := []*entity.Track{
		{ID: "t1", Source: entity.TrackSourceZvuk, MediaID: "m1", Duration: 100},
		{ID: "t2", Source: entity.TrackSourceZvuk, MediaID: "m2", Duration: 100},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: false})

	mediaClient := repository.NewMockMediaClient()
	mediaClient.EnsureFn = func(items []map[string]any) ([]string, error) {
		// A concurrent skip removes the first track while the download is in flight.
		redisc.RemoveAt(ctx, rdb, roomID, 0)
		return []string{"m1", "m2"}, nil
	}
	uc := NewMediaUsecase(mediaClient, testConfig(), testLog2, rdb)

	if !uc.EnsureRoomMedia(ctx, roomID) {
		t.Fatal("expected URL to be stamped on the shifted track")
	}
	q, _ := redisc.GetQueue(ctx, rdb, roomID)
	if len(q) != 1 || q[0].ID != "t2" {
		t.Fatalf("expected queue [t2], got %+v", q)
	}
	if q[0].URL != "/api/music/m2" {
		t.Fatalf("t2 must get its URL despite the index shift, got %q", q[0].URL)
	}
}

// Regression for the "added a Zvuk track and it disappeared" report: a room
// that finished its queue long ago has a stale LastSyncAt. Adding a fresh
// external track (no audio URL yet) must NOT make the worker treat it as
// "stuck loading" and drop it on the first tick.
func TestSyncAfterEnqueueResetsStaleLoadingAnchor(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "STALEADD"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{{
		ID: "z1", Source: entity.TrackSourceZvuk, MediaID: "m1",
		Title: "Zvuk Song", Duration: 200, SourceURL: "https://zvuk.com/track/110329025",
	}}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{
		CurrentIndex: 0, IsPlaying: false, Position: 0,
		LastSyncAt:    time.Now().Add(-10 * time.Minute),
		LastAdvanceAt: time.Now().Add(-10 * time.Minute),
	})

	uc.SyncAfterEnqueue(ctx, roomID)
	ps, _ := redisc.GetPlayback(ctx, rdb, roomID)
	if ps.IsPlaying {
		t.Fatal("unloaded track must hold the clock")
	}
	if age := time.Since(ps.LoadingSince); age > time.Second {
		t.Fatalf("loading marker must be reset to now, age=%v", age)
	}
	if uc.SkipIfStillLoading(ctx, roomID, time.Minute) {
		t.Fatal("freshly enqueued track was dropped as stuck")
	}
	if q, _ := redisc.GetQueue(ctx, rdb, roomID); len(q) != 1 {
		t.Fatalf("fresh track must stay in the queue, got %+v", q)
	}
}

// Legacy held state with a zero anchor must get its loading timer started on
// first observation instead of being skipped instantly or waiting forever.
func TestSkipIfStillLoadingStartsTimerForZeroAnchor(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "LEGACYHOLD"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{{ID: "z1", Source: entity.TrackSourceZvuk, MediaID: "m1", Duration: 200}}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{CurrentIndex: 0})
	if uc.SkipIfStillLoading(ctx, roomID, time.Minute) {
		t.Fatal("zero anchor must start the timer, not skip")
	}
	ps, _ := redisc.GetPlayback(ctx, rdb, roomID)
	if ps.LoadingSince.IsZero() {
		t.Fatal("zero loading marker must be stamped with now")
	}
	if q, _ := redisc.GetQueue(ctx, rdb, roomID); len(q) != 1 {
		t.Fatalf("track must stay queued, got %+v", q)
	}
	// After the timeout really elapsed the broken track is skipped.
	redisc.SetPlaybackField(ctx, rdb, roomID, "loading_since", time.Now().Add(-2*time.Minute).Format(time.RFC3339Nano))
	if !uc.SkipIfStillLoading(ctx, roomID, time.Minute) {
		t.Fatal("expected the stuck track to be skipped after the timeout")
	}
}

// Finish is the single validated "current track is over" transition used by
// both the worker tick and listener "ended" hints. It must only act on the
// exact current track, near its end, and only once.
func TestFinishIsValidatedAndIdempotent(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "FINISH"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{
		{ID: "t1", Duration: 100, URL: "/api/music/t1"},
		{ID: "t2", Duration: 100, URL: "/api/music/t2"},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{
		CurrentIndex: 0, IsPlaying: true, LastSyncAt: time.Now(),
	})

	if uc.Finish(ctx, roomID, "", "ended") {
		t.Fatal("empty track id must be rejected")
	}
	if uc.Finish(ctx, roomID, "nope", "ended") {
		t.Fatal("ended for a track that is not current must be ignored")
	}
	if uc.Finish(ctx, roomID, "t1", "ended") {
		t.Fatal("ended far before the end of the track must be ignored")
	}
	redisc.SetPlaybackField(ctx, rdb, roomID, "last_sync_at", time.Now().Add(-99*time.Second).Format(time.RFC3339Nano))
	if !uc.Finish(ctx, roomID, "t1", "ended") {
		t.Fatal("expected ended near the end of the current track to advance")
	}
	if uc.Finish(ctx, roomID, "t1", "ended") {
		t.Fatal("duplicate/late ended hint must not skip the next track")
	}
	q, _ := redisc.GetQueue(ctx, rdb, roomID)
	if len(q) != 1 || q[0].ID != "t2" {
		t.Fatalf("expected exactly one advance to [t2], got %+v", q)
	}
}

// Every listener's audio ends at roughly the same moment: all of them send
// "ended", yet the room must advance exactly once.
func TestConcurrentFinishAdvancesOnce(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "FINISH-RACE"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{
		{ID: "t1", Duration: 100, URL: "/api/music/t1"},
		{ID: "t2", Duration: 100, URL: "/api/music/t2"},
		{ID: "t3", Duration: 100, URL: "/api/music/t3"},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{
		CurrentIndex: 0, IsPlaying: true, LastSyncAt: time.Now().Add(-99 * time.Second),
	})

	var wg sync.WaitGroup
	var changed atomic.Int32
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if uc.Finish(ctx, roomID, "t1", "ended") {
				changed.Add(1)
			}
		}()
	}
	wg.Wait()

	if got := changed.Load(); got != 1 {
		t.Fatalf("expected exactly one successful finish, got %d", got)
	}
	q, _ := redisc.GetQueue(ctx, rdb, roomID)
	if len(q) != 2 || q[0].ID != "t2" || q[1].ID != "t3" {
		t.Fatalf("expected [t2 t3], got %+v", q)
	}
}

// An explicit skip (controller next with a track id / skip vote) acts only on
// the named track; a repeat or stale id is a no-op.
func TestSkipCurrentRequiresMatchingTrack(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "SKIPID"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{
		{ID: "t1", URL: "/api/music/t1"},
		{ID: "t2", URL: "/api/music/t2"},
		{ID: "t3", URL: "/api/music/t3"},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true})

	if uc.SkipCurrent(ctx, roomID, "wrong", "controller-next") {
		t.Fatal("skip for a non-current track must be ignored")
	}
	if !uc.SkipCurrent(ctx, roomID, "t1", "controller-next") {
		t.Fatal("expected skip of the current track to advance")
	}
	if uc.SkipCurrent(ctx, roomID, "t1", "controller-next") {
		t.Fatal("second skip with the old track id must not skip t2")
	}
	q, _ := redisc.GetQueue(ctx, rdb, roomID)
	if len(q) != 2 || q[0].ID != "t2" {
		t.Fatalf("expected [t2 t3], got %+v", q)
	}
}

// A held (loading, not yet playing) track can still be skipped explicitly by
// its controller using its track id.
func TestSkipCurrentWorksWhileLoading(t *testing.T) {
	_, rdb := newPlaybackTestRedis(t)
	ctx := context.Background()
	roomID := "SKIPLOAD"
	uc := NewPlaybackUsecase(rdb)

	tracks := []*entity.Track{
		{ID: "z1", Source: entity.TrackSourceZvuk, MediaID: "m1", Duration: 100},
		{ID: "t2", URL: "/api/music/t2", Duration: 100},
	}
	setupPlaybackRoom(t, rdb, roomID, tracks, &redisc.PlaybackState{CurrentIndex: 0})
	uc.SyncAfterEnqueue(ctx, roomID)
	if ps, _ := redisc.GetPlayback(ctx, rdb, roomID); ps.IsPlaying {
		t.Fatal("expected held state before skip")
	}
	if !uc.SkipCurrent(ctx, roomID, "z1", "controller-next") {
		t.Fatal("expected a loading track to be skippable by id")
	}
	ps, _ := redisc.GetPlayback(ctx, rdb, roomID)
	if !ps.IsPlaying {
		t.Fatal("next ready track must start playing")
	}
}
