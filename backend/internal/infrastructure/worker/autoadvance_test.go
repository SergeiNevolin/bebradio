package worker

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bebradio/backend-go/internal/config"
	"github.com/bebradio/backend-go/internal/delivery/ws"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/domain/repository"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/bebradio/backend-go/internal/usecase"
	"github.com/redis/go-redis/v9"
)

var workerLog = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

type workerDeps struct {
	w           *AutoAdvance
	tracks      *repository.MockTrackRepo
	roomRepo    *repository.MockRoomRepo
	streamRepo  *repository.MockStreamRepo
	stream      *usecase.StreamUsecase
	rdb         *redis.Client
	radio       *usecase.RadioUsecase
	room        *usecase.RoomUsecase
	mediaClient *repository.MockMediaClient
	ctx         context.Context
}

func setupWorker(t *testing.T) *workerDeps {
	t.Helper()
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	streamRepo := repository.NewMockStreamRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	tracks := repository.NewMockTrackRepo()

	cfg := &config.Config{
		RadioRefillAt:       1,
		RadioBatch:          3,
		MaxDuration:         3600,
		AutoAdvanceInterval: 2.0,
		AutoAdvanceGrace:    2.5,
	}

	roomUC := usecase.NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, workerLog, rdb)
	streamUC := usecase.NewStreamUsecase(streamRepo, roomRepo, userRepo, workerLog, rdb)
	playbackUC := usecase.NewPlaybackUsecase(rdb)
	mediaUC := usecase.NewMediaUsecase(mediaClient, cfg, workerLog, rdb)
	radioUC := usecase.NewRadioUsecase(mediaClient, tracks, cfg, workerLog, rdb)
	refiller := usecase.NewMashupRadioRefiller(tracks, cfg, workerLog, rdb)
	manager := ws.NewConnectionManager(workerLog)

	w := NewAutoAdvance(roomUC, playbackUC, mediaUC, radioUC, manager, cfg, rdb, workerLog, streamUC, refiller)
	return &workerDeps{w: w, tracks: tracks, roomRepo: roomRepo, streamRepo: streamRepo, stream: streamUC, rdb: rdb, radio: radioUC, room: roomUC, mediaClient: mediaClient, ctx: context.Background()}
}

func saveStream(t *testing.T, d *workerDeps, streamID string, enabled bool) *entity.Stream {
	t.Helper()
	st := entity.NewStream(streamID, "Stream", "owner1")
	st.Features.MashupRadio.Enabled = enabled
	if err := d.streamRepo.Save(st); err != nil {
		t.Fatal(err)
	}
	return st
}

func readyTrack(id, title, artist string) *entity.Track {
	return &entity.Track{ID: id, Source: entity.TrackSourceUpload, Title: title, Artist: artist, Duration: 180, Status: entity.TrackStatusReady}
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestTickRefillsColdStream(t *testing.T) {
	d := setupWorker(t)
	st := saveStream(t, d, "COLD", true)
	d.tracks.Create(readyTrack("m1", "Bootleg A", "DJ X"))
	d.tracks.Create(readyTrack("m2", "Bootleg B", "DJ Y"))

	if _, err := d.stream.GetOrLoadStream(d.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	d.w.tick(d.ctx)

	waitFor(t, "queue refill", func() bool {
		n, _ := redisc.GetQueueLen(d.ctx, d.rdb, st.Ref())
		return n == 2
	})
	ps, _ := redisc.GetPlayback(d.ctx, d.rdb, st.Ref())
	if ps == nil || !ps.IsPlaying {
		t.Error("expected the stream to be playing after refill")
	}
}

func TestTickLoopsExhaustedStreamLibrary(t *testing.T) {
	d := setupWorker(t)
	st := saveStream(t, d, "LOOP", true)
	tr := readyTrack("m1", "Bootleg A", "DJ X")
	tr.MediaID = "media-m1"
	d.tracks.Create(tr)

	if _, err := d.stream.GetOrLoadStream(d.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	if err := redisc.AddRadioSeen(d.ctx, d.rdb, st.Ref(), tr.MediaID); err != nil {
		t.Fatal(err)
	}
	d.w.tick(d.ctx)

	waitFor(t, "library loop refill", func() bool {
		n, _ := redisc.GetQueueLen(d.ctx, d.rdb, st.Ref())
		return n == 1
	})
	ps, _ := redisc.GetPlayback(d.ctx, d.rdb, st.Ref())
	if ps == nil || !ps.IsPlaying {
		t.Error("expected the stream to restart after the library was exhausted")
	}
}

func TestTickLeavesDisabledMashupStreamEmpty(t *testing.T) {
	d := setupWorker(t)
	st := saveStream(t, d, "OFF", false)
	d.tracks.Create(readyTrack("m1", "Bootleg A", "DJ X"))
	if _, err := d.stream.GetOrLoadStream(d.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	d.w.tick(d.ctx)
	time.Sleep(200 * time.Millisecond)
	if n, _ := redisc.GetQueueLen(d.ctx, d.rdb, st.Ref()); n != 0 {
		t.Errorf("expected empty queue with mashup radio off, got %d", n)
	}
}

func TestStreamAdvancesFinishedTrack(t *testing.T) {
	d := setupWorker(t)
	st := saveStream(t, d, "ADV", true)
	d.tracks.Create(readyTrack("m1", "Bootleg A", "DJ X"))
	d.tracks.Create(readyTrack("m2", "Bootleg B", "DJ Y"))
	if _, err := d.stream.GetOrLoadStream(d.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-10 * time.Minute)
	redisc.SetQueue(d.ctx, d.rdb, st.Ref(), []*entity.Track{readyTrack("q1", "Queued", "DJ Z")})
	redisc.SetPlayback(d.ctx, d.rdb, st.Ref(), &redisc.PlaybackState{
		CurrentIndex: 0, IsPlaying: true, Position: 0,
		LastSyncAt: past, CurrentStartedAt: past,
	})

	d.w.processStream(d.ctx, st.Ref())

	waitFor(t, "finished track popped", func() bool {
		tracks, _ := redisc.GetQueue(d.ctx, d.rdb, st.Ref())
		for _, tr := range tracks {
			if tr.ID == "q1" {
				return false
			}
		}
		return true
	})
	waitFor(t, "post-advance refill", func() bool {
		n, _ := redisc.GetQueueLen(d.ctx, d.rdb, st.Ref())
		return n == 2
	})
}

func TestStuckFillingFlagBusted(t *testing.T) {
	d := setupWorker(t)
	st := saveStream(t, d, "STUCK", true)
	d.tracks.Create(readyTrack("m1", "Bootleg A", "DJ X"))
	if _, err := d.stream.GetOrLoadStream(d.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	redisc.ClaimRadioFilling(d.ctx, d.rdb, st.Ref())

	d.w.processStream(d.ctx, st.Ref())

	waitFor(t, "refill past stuck flag", func() bool {
		n, _ := redisc.GetQueueLen(d.ctx, d.rdb, st.Ref())
		return n == 1
	})
	ps, _ := redisc.GetPlayback(d.ctx, d.rdb, st.Ref())
	if ps == nil || !ps.IsPlaying || ps.RadioFilling {
		t.Errorf("expected playing with filling cleared, got %+v", ps)
	}
}

func TestStarvedStreamStaysPaused(t *testing.T) {
	d := setupWorker(t)
	st := saveStream(t, d, "STARVED", true)
	if _, err := d.stream.GetOrLoadStream(d.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	d.w.tick(d.ctx)
	time.Sleep(200 * time.Millisecond)
	if n, _ := redisc.GetQueueLen(d.ctx, d.rdb, st.Ref()); n != 0 {
		t.Errorf("expected empty queue with no library tracks, got %d", n)
	}
}

func TestTickIgnoresPlainRoom(t *testing.T) {
	d := setupWorker(t)
	roomID := "PLAIN"
	rm := entity.NewRoom(roomID, "Plain", "owner1")
	if err := d.roomRepo.Save(rm); err != nil {
		t.Fatal(err)
	}
	d.tracks.Create(readyTrack("m1", "Bootleg A", "DJ X"))
	if _, err := d.room.GetOrLoadRoom(d.ctx, roomID); err != nil {
		t.Fatal(err)
	}
	d.w.tick(d.ctx)
	time.Sleep(200 * time.Millisecond)
	if n, _ := redisc.GetQueueLen(d.ctx, d.rdb, rm.Ref()); n != 0 {
		t.Errorf("expected plain room to stay empty, got %d", n)
	}
}

func liveRoom(t *testing.T, d *workerDeps, roomID string, tracks []*entity.Track, startedAt time.Time) {
	t.Helper()
	rm := entity.NewRoom(roomID, "Live", "owner1")
	if err := d.roomRepo.Save(rm); err != nil {
		t.Fatal(err)
	}
	// Real queue tracks carry a playable URL once their audio is cached.
	for _, tr := range tracks {
		if tr.URL == "" {
			tr.URL = "/api/music/" + tr.ID
		}
	}
	redisc.SetQueue(d.ctx, d.rdb, rm.Ref(), tracks)
	redisc.SetPlayback(d.ctx, d.rdb, rm.Ref(), &redisc.PlaybackState{
		CurrentIndex: 0, IsPlaying: true, Position: 0,
		LastSyncAt: startedAt, CurrentStartedAt: startedAt,
	})
	redisc.SetPresence(d.ctx, d.rdb, rm.Ref(), "addr1", &entity.PresenceInfo{ID: "u1", Name: "Listener"})
}

func TestProcessRoomWithListenersAdvancesFinishedTrack(t *testing.T) {
	d := setupWorker(t)
	roomID := "LIVEADV"
	past := time.Now().Add(-10 * time.Minute)
	liveRoom(t, d, roomID, []*entity.Track{
		{ID: "t1", Title: "Old", Duration: 100},
		{ID: "t2", Title: "Next", Duration: 100},
	}, past)

	d.w.processRoom(d.ctx, entity.NewRoomRef(roomID))

	tracks, _ := redisc.GetQueue(d.ctx, d.rdb, roomID)
	if len(tracks) != 1 || tracks[0].ID != "t2" {
		t.Fatalf("expected advance to t2, queue=%v", tracks)
	}
}

// A fresh external track is queued without an audio URL. The worker must
// hold the clock while it is loading, then start it from 0 once the URL is
// stamped — never let the clock run during the download.
func TestRoomHoldsClockUntilAudioReadyThenStarts(t *testing.T) {
	d := setupWorker(t)
	roomID := "HOLD"
	rm := entity.NewRoom(roomID, "Hold", "owner1")
	d.roomRepo.Save(rm)
	tr := &entity.Track{ID: "z1", Source: entity.TrackSourceZvuk, MediaID: "m1", Duration: 100}
	redisc.SetQueue(d.ctx, d.rdb, rm.Ref(), []*entity.Track{tr})
	redisc.SetPlayback(d.ctx, d.rdb, rm.Ref(), &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true, LastSyncAt: time.Now()})
	redisc.SetPresence(d.ctx, d.rdb, rm.Ref(), "addr", &entity.PresenceInfo{ID: "u1", Name: "Listener"})

	d.w.processRoom(d.ctx, rm.Ref())
	ps, _ := redisc.GetPlayback(d.ctx, d.rdb, rm.Ref())
	if ps.IsPlaying || ps.Position != 0 {
		t.Fatalf("clock must be held while audio is loading, got %+v", ps)
	}

	// The media cache finishes: the URL is stamped onto the queue track.
	q, _ := redisc.GetQueue(d.ctx, d.rdb, rm.Ref())
	q[0].URL = "/api/music/m1"
	redisc.SetQueueAt(d.ctx, d.rdb, rm.Ref(), 0, q[0])

	d.w.processRoom(d.ctx, rm.Ref())
	ps, _ = redisc.GetPlayback(d.ctx, d.rdb, rm.Ref())
	if !ps.IsPlaying {
		t.Fatal("expected playback to start once the audio URL is ready")
	}
	if ps.Elapsed(time.Now()) > 1 {
		t.Fatalf("track must start from 0, got elapsed %v", ps.Elapsed(time.Now()))
	}
}

// The media download runs in the background: the tick must return
// immediately (it used to block on Ensure for the whole download, freezing
// every other room on the worker), and once the URL is stamped the held track
// starts at 0.
func TestRoomDownloadsMediaInBackgroundThenStartsAtZero(t *testing.T) {
	d := setupWorker(t)
	roomID := "BGLOAD"
	rm := entity.NewRoom(roomID, "BackgroundLoad", "owner1")
	d.roomRepo.Save(rm)
	redisc.SetQueue(d.ctx, d.rdb, rm.Ref(), []*entity.Track{
		{ID: "z1", Source: entity.TrackSourceZvuk, MediaID: "m1", Duration: 100},
	})
	redisc.SetPlayback(d.ctx, d.rdb, rm.Ref(), &redisc.PlaybackState{CurrentIndex: 0})
	redisc.SetPresence(d.ctx, d.rdb, rm.Ref(), "addr", &entity.PresenceInfo{ID: "u1", Name: "Listener"})

	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	d.mediaClient.EnsureFn = func(items []map[string]any) ([]string, error) {
		entered <- struct{}{}
		<-release
		out := make([]string, 0, len(items))
		for _, it := range items {
			if id, ok := it["media_id"].(string); ok {
				out = append(out, id)
			}
		}
		return out, nil
	}

	done := make(chan struct{})
	go func() {
		d.w.processRoom(d.ctx, rm.Ref())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("processRoom blocked on media download")
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("expected background media ensure to start")
	}
	// While the download is blocked the clock must still be held at 0.
	if ps, _ := redisc.GetPlayback(d.ctx, d.rdb, rm.Ref()); ps.IsPlaying {
		t.Fatal("clock must stay held while the download is in flight")
	}

	close(release)
	waitFor(t, "track to start after background download", func() bool {
		ps, _ := redisc.GetPlayback(d.ctx, d.rdb, rm.Ref())
		return ps != nil && ps.IsPlaying
	})
	q, _ := redisc.GetQueue(d.ctx, d.rdb, rm.Ref())
	if q[0].URL != "/api/music/m1" {
		t.Fatalf("expected URL stamped on the track, got %q", q[0].URL)
	}
	ps, _ := redisc.GetPlayback(d.ctx, d.rdb, rm.Ref())
	if ps.Elapsed(time.Now()) > 1 {
		t.Fatalf("track must start at 0 after the download, elapsed=%v", ps.Elapsed(time.Now()))
	}
}

func TestProcessRoomHealthyQueueUntouched(t *testing.T) {
	d := setupWorker(t)
	roomID := "LIVEOK"
	liveRoom(t, d, roomID, []*entity.Track{
		{ID: "t1", Title: "Fresh", Duration: 600},
		{ID: "t2", Title: "Next", Duration: 100},
		{ID: "t3", Title: "Later", Duration: 100},
	}, time.Now())

	d.w.processRoom(d.ctx, entity.NewRoomRef(roomID))

	tracks, _ := redisc.GetQueue(d.ctx, d.rdb, roomID)
	if len(tracks) != 3 || tracks[0].ID != "t1" {
		t.Fatalf("expected untouched queue, got %v", tracks)
	}
	if ps, _ := redisc.GetPlayback(d.ctx, d.rdb, roomID); ps == nil || !ps.IsPlaying || ps.CurrentIndex != 0 {
		t.Fatalf("expected playback intact, got %+v", ps)
	}
}

func idleRoom(t *testing.T, d *workerDeps, roomID string) *entity.Room {
	t.Helper()
	rm := entity.NewRoom(roomID, "Idle", "owner1")
	if err := d.roomRepo.Save(rm); err != nil {
		t.Fatal(err)
	}
	redisc.SetPlayback(d.ctx, d.rdb, rm.Ref(), &redisc.PlaybackState{})
	return rm
}

func TestReapIdleRoom(t *testing.T) {
	d := setupWorker(t)
	rm := idleRoom(t, d, "REAP")
	ref := rm.Ref()

	if reaped := d.w.reapIfIdle(d.ctx, ref); reaped {
		t.Fatal("first sighting must only start the idle clock")
	}
	old := time.Now().Add(-25 * time.Hour)
	if err := redisc.SetIdleSince(d.ctx, d.rdb, rm.ID, old); err != nil {
		t.Fatal(err)
	}
	if reaped := d.w.reapIfIdle(d.ctx, ref); !reaped {
		t.Fatal("expected long-idle room to be reaped")
	}
	if ps, _ := redisc.GetPlayback(d.ctx, d.rdb, ref); ps != nil {
		t.Errorf("expected playback hash gone, got %+v", ps)
	}
	if _, ok := redisc.GetIdleSince(d.ctx, d.rdb, rm.ID); ok {
		t.Error("expected the idle marker gone with the room")
	}
}

func TestNoReapFreshIdleRoom(t *testing.T) {
	d := setupWorker(t)
	rm := idleRoom(t, d, "FRESH")
	if reaped := d.w.reapIfIdle(d.ctx, rm.Ref()); reaped {
		t.Fatal("fresh idle room must not be reaped")
	}
	if _, ok := redisc.GetIdleSince(d.ctx, d.rdb, rm.ID); !ok {
		t.Error("expected the idle clock to be started")
	}
}

func TestNoReapActiveRoom(t *testing.T) {
	d := setupWorker(t)
	rm := idleRoom(t, d, "BUSY")
	redisc.SetQueue(d.ctx, d.rdb, rm.Ref(), []*entity.Track{readyTrack("q1", "Queued", "DJ Z")})
	old := time.Now().Add(-72 * time.Hour)
	if err := redisc.SetIdleSince(d.ctx, d.rdb, rm.ID, old); err != nil {
		t.Fatal(err)
	}
	if reaped := d.w.reapIfIdle(d.ctx, rm.Ref()); reaped {
		t.Fatal("room with queued tracks must not be reaped")
	}
	if n, _ := redisc.GetQueueLen(d.ctx, d.rdb, rm.Ref()); n != 1 {
		t.Errorf("expected queue intact, len=%d", n)
	}
}

// End-to-end regression for the reported bug: a room finished its queue long
// ago (stale timestamps), the user adds a Zvuk track (no URL yet). The worker
// tick must keep it and wait for the download, not treat it as a stuck track
// and remove it one tick later. Once the URL is stamped it starts from 0.
func TestFreshTrackAfterIdleIsNotDroppedAsStuck(t *testing.T) {
	d := setupWorker(t)
	roomID := "IDLEADD"
	rm := entity.NewRoom(roomID, "IdleAdd", "owner1")
	d.roomRepo.Save(rm)
	redisc.SetPlayback(d.ctx, d.rdb, rm.Ref(), &redisc.PlaybackState{
		CurrentIndex: 0, IsPlaying: false, Position: 0,
		LastSyncAt:    time.Now().Add(-10 * time.Minute),
		LastAdvanceAt: time.Now().Add(-10 * time.Minute),
	})
	redisc.SetPresence(d.ctx, d.rdb, rm.Ref(), "addr", &entity.PresenceInfo{ID: "u1", Name: "Listener"})
	redisc.SetQueue(d.ctx, d.rdb, rm.Ref(), []*entity.Track{{
		ID: "z1", Source: entity.TrackSourceZvuk, MediaID: "m1", Duration: 200,
		SourceURL: "https://zvuk.com/track/110329025",
	}})
	if !d.w.playback.SyncAfterEnqueue(d.ctx, rm.Ref()) {
		t.Fatal("expected the enqueue to update the playback state")
	}

	d.w.processRoom(d.ctx, rm.Ref())

	q, _ := redisc.GetQueue(d.ctx, d.rdb, rm.Ref())
	if len(q) != 1 || q[0].ID != "z1" {
		t.Fatalf("fresh track was dropped on the first tick: %+v", q)
	}
	if ps, _ := redisc.GetPlayback(d.ctx, d.rdb, rm.Ref()); ps.IsPlaying {
		t.Fatal("clock must be held until the audio URL is ready")
	}

	// The media service finishes: URL stamped; the next tick starts from 0.
	q[0].URL = "/api/music/m1"
	redisc.SetQueueAt(d.ctx, d.rdb, rm.Ref(), 0, q[0])
	d.w.processRoom(d.ctx, rm.Ref())
	ps, _ := redisc.GetPlayback(d.ctx, d.rdb, rm.Ref())
	if !ps.IsPlaying {
		t.Fatal("expected playback to start once the URL is ready")
	}
	if ps.Elapsed(time.Now()) > 1 {
		t.Fatalf("track must start from 0, elapsed=%v", ps.Elapsed(time.Now()))
	}
}

// The shared timeline is authoritative: a finished track advances even when
// nobody is connected, and media for the next one is prepared in advance.
func TestRoomAdvancesWithoutListeners(t *testing.T) {
	d := setupWorker(t)
	roomID := "NOLISTEN"
	rm := entity.NewRoom(roomID, "NoListeners", "owner1")
	d.roomRepo.Save(rm)
	past := time.Now().Add(-10 * time.Minute)
	redisc.SetQueue(d.ctx, d.rdb, rm.Ref(), []*entity.Track{
		{ID: "t1", URL: "/api/music/t1", Duration: 100},
		{ID: "t2", URL: "/api/music/t2", Duration: 100},
	})
	redisc.SetPlayback(d.ctx, d.rdb, rm.Ref(), &redisc.PlaybackState{
		CurrentIndex: 0, IsPlaying: true, LastSyncAt: past, CurrentStartedAt: past,
	})

	d.w.processRoom(d.ctx, rm.Ref())

	tracks, _ := redisc.GetQueue(d.ctx, d.rdb, rm.Ref())
	if len(tracks) != 1 || tracks[0].ID != "t2" {
		t.Fatalf("expected the finished track to advance without listeners, queue=%v", tracks)
	}
	ps, _ := redisc.GetPlayback(d.ctx, d.rdb, rm.Ref())
	if !ps.IsPlaying || ps.CurrentIndex != 0 {
		t.Fatalf("expected t2 playing from 0, got %+v", ps)
	}
}

// The Finish transition is driven purely by the server wall clock: before the
// deadline nothing happens; past duration+grace the room advances even though
// no listener is connected and nobody reported an "ended" event.
func TestRoomAutoAdvanceIsDrivenByServerClockOnly(t *testing.T) {
	d := setupWorker(t)
	roomID := "CLOCKONLY"
	rm := entity.NewRoom(roomID, "Clock", "owner1")
	d.roomRepo.Save(rm)
	redisc.SetQueue(d.ctx, d.rdb, rm.Ref(), []*entity.Track{
		{ID: "t1", URL: "/api/music/t1", Duration: 100},
		{ID: "t2", URL: "/api/music/t2", Duration: 100},
	})
	grace := d.w.config.AutoAdvanceGrace

	// One second before the deadline: the queue must stay untouched.
	before := time.Duration((100 + grace - 1) * float64(time.Second))
	redisc.SetPlayback(d.ctx, d.rdb, rm.Ref(), &redisc.PlaybackState{
		CurrentIndex: 0, IsPlaying: true, LastSyncAt: time.Now().Add(-before),
	})
	d.w.processRoom(d.ctx, rm.Ref())
	if q, _ := redisc.GetQueue(d.ctx, d.rdb, rm.Ref()); len(q) != 2 || q[0].ID != "t1" {
		t.Fatalf("advanced before the server clock was due: %+v", q)
	}

	// Past duration+grace: advance without any client or presence.
	overdue := time.Duration((100 + grace + 0.5) * float64(time.Second))
	redisc.SetPlaybackField(d.ctx, d.rdb, rm.Ref(), "last_sync_at", time.Now().Add(-overdue).Format(time.RFC3339Nano))
	d.w.processRoom(d.ctx, rm.Ref())
	q, _ := redisc.GetQueue(d.ctx, d.rdb, rm.Ref())
	if len(q) != 1 || q[0].ID != "t2" {
		t.Fatalf("expected advance on the server deadline, queue=%+v", q)
	}
}

// Regression: existing streams had state hashes with radio_filling="0"
// (written by the old SetPlayback). ClaimRadioFilling used HSetNX on that
// field, which always failed, so the stream never refilled again and stopped
// forever after its queue drained.
func TestStreamRefillNotBlockedByLegacyRadioFillingField(t *testing.T) {
	d := setupWorker(t)
	st := saveStream(t, d, "LEGACYFILL", true)
	tr := readyTrack("m1", "A", "X")
	tr.MediaID = "sm1"
	d.tracks.Create(tr)
	if _, err := d.stream.GetOrLoadStream(d.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	if err := redisc.SetPlaybackField(d.ctx, d.rdb, st.Ref(), "radio_filling", "0"); err != nil {
		t.Fatal(err)
	}

	d.w.tick(d.ctx)

	waitFor(t, "refill despite legacy radio_filling=0 field", func() bool {
		n, _ := redisc.GetQueueLen(d.ctx, d.rdb, st.Ref())
		return n == 1
	})
	ps, _ := redisc.GetPlayback(d.ctx, d.rdb, st.Ref())
	if !ps.IsPlaying {
		t.Error("expected stream to start playing after the refill")
	}
}

// A stream keeps cycling through the library: after the queue drains, the
// exhausted radio_seen set is reset and the tracks play again (round 2, 3...).
func TestStreamKeepsCyclingLibraryAfterQueueDrains(t *testing.T) {
	d := setupWorker(t)
	st := saveStream(t, d, "CYCLING", true)
	tr1 := readyTrack("m1", "A", "X")
	tr1.MediaID = "sm1"
	tr2 := readyTrack("m2", "B", "Y")
	tr2.MediaID = "sm2"
	d.tracks.Create(tr1)
	d.tracks.Create(tr2)
	if _, err := d.stream.GetOrLoadStream(d.ctx, st.ID); err != nil {
		t.Fatal(err)
	}
	redisc.SetQueue(d.ctx, d.rdb, st.Ref(), []*entity.Track{
		{ID: "m1", Source: entity.TrackSourceUpload, Title: "A", Duration: 100, Status: entity.TrackStatusReady, MediaID: "sm1"},
	})
	old := time.Now().Add(-time.Hour)
	redisc.SetPlayback(d.ctx, d.rdb, st.Ref(), &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true, LastSyncAt: old, CurrentStartedAt: old})

	for round := 0; round < 6; round++ {
		// The current track finishes on the server clock.
		redisc.SetPlaybackField(d.ctx, d.rdb, st.Ref(), "last_sync_at", time.Now().Add(-time.Hour).Format(time.RFC3339Nano))
		d.w.processStream(d.ctx, st.Ref())
		waitFor(t, "stream keeps a non-empty queue after every round", func() bool {
			ps, _ := redisc.GetPlayback(d.ctx, d.rdb, st.Ref())
			n, _ := redisc.GetQueueLen(d.ctx, d.rdb, st.Ref())
			return n > 0 && ps != nil && ps.IsPlaying && ps.RadioFilling == false
		})
		tr, _ := redisc.GetQueue(d.ctx, d.rdb, st.Ref())
		if tr[0].ID != "m1" && tr[0].ID != "m2" {
			t.Fatalf("round %d: unexpected current track %q", round, tr[0].ID)
		}
	}
}
