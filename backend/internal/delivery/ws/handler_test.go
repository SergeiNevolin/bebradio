package ws

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/bebradio/backend-go/internal/config"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/domain/repository"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/bebradio/backend-go/internal/usecase"
	"github.com/gorilla/websocket"
	"github.com/redis/go-redis/v9"
)

var handlerLog = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

type handlerDeps struct {
	manager     *ConnectionManager
	room        *usecase.RoomUsecase
	roomRepo    *repository.MockRoomRepo
	userRepo    *repository.MockUserRepo
	trackRepo   *repository.MockTrackRepo
	radio       *usecase.RadioUsecase
	media       *usecase.MediaUsecase
	mediaClient *repository.MockMediaClient
	handler     *Handler
	rdb         *redis.Client
}

func setupHandler(t *testing.T) *handlerDeps {
	t.Helper()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()

	cfg := &config.Config{
		RadioRefillAt:    3,
		RadioBatch:       3,
		MaxDuration:      3600,
		AutoAdvanceGrace: 2.5,
	}

	roomUC := usecase.NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, handlerLog, rdb)
	playbackUC := usecase.NewPlaybackUsecase(rdb)
	chatUC := usecase.NewChatUsecase(roomRepo, handlerLog, rdb)
	trackRepo := repository.NewMockTrackRepo()
	radioUC := usecase.NewRadioUsecase(mediaClient, trackRepo, cfg, handlerLog, rdb)
	mediaUC := usecase.NewMediaUsecase(mediaClient, cfg, handlerLog, rdb)

	manager := NewConnectionManager(handlerLog)
	handler := NewHandler(manager, roomUC, playbackUC, chatUC, radioUC, mediaUC, cfg, rdb, handlerLog)

	return &handlerDeps{
		manager:     manager,
		room:        roomUC,
		roomRepo:    roomRepo,
		userRepo:    userRepo,
		trackRepo:   trackRepo,
		radio:       radioUC,
		media:       mediaUC,
		mediaClient: mediaClient,
		handler:     handler,
		rdb:         rdb,
	}
}

func storeRoomRedis(t *testing.T, d *handlerDeps, rm *entity.Room, tracks []*entity.Track, ps *redisc.PlaybackState) {
	t.Helper()
	ctx := context.Background()
	d.roomRepo.Save(rm)
	if ps == nil {
		ps = &redisc.PlaybackState{}
	}
	redisc.SetPlayback(ctx, d.rdb, rm.ID, ps)
	if len(tracks) > 0 {
		redisc.SetQueue(ctx, d.rdb, rm.ID, tracks)
	}
}

func TestBackgroundRefillAddsTracks(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()

	mediaClient := repository.NewMockMediaClient()
	mediaClient.RelatedFn = func(sourceURL string, limit int) ([]string, error) {
		return []string{"https://youtube.com/watch?v=1", "https://youtube.com/watch?v=2"}, nil
	}
	mediaClient.ResolveFn = func(url string) (map[string]any, error) {
		return map[string]any{
			"title":      "Radio Song",
			"artist":     "Radio Artist",
			"duration":   200,
			"source_url": url,
			"media_id":   "media_" + url,
			"id":         "row_" + url,
		}, nil
	}

	d.radio = usecase.NewRadioUsecase(mediaClient, d.trackRepo, d.handler.config, handlerLog, d.rdb)
	d.handler.radio = d.radio

	rm := entity.NewRoom("R1", "Test Room", "owner1")
	rm.AutoRadio = true
	tracks := []*entity.Track{{ID: "existing", Title: "Existing Track", Duration: 300}}
	ps := &redisc.PlaybackState{
		IsPlaying:    true,
		RadioSeedURL: "https://youtube.com/watch?v=seed",
		LastSyncAt:   time.Now(),
	}
	storeRoomRedis(t, d, rm, tracks, ps)

	d.handler.backgroundRefill(ctx, rm, rm.ID)

	finalTracks, _ := redisc.GetQueue(ctx, d.rdb, rm.ID)
	if len(finalTracks) != 3 {
		t.Fatalf("expected 3 tracks after refill (1 existing + 2 radio), got %d", len(finalTracks))
	}

	finalPs, _ := redisc.GetPlayback(ctx, d.rdb, rm.ID)
	if finalPs.RadioFilling {
		t.Error("RadioFilling should be false after backgroundRefill completes")
	}

	for _, track := range finalTracks[1:] {
		if track.AddedBy != "Radio" {
			t.Errorf("expected added_by 'Radio', got '%s'", track.AddedBy)
		}
		if track.MediaID == "" {
			t.Error("expected non-empty media_id for radio track")
		}
	}
}

func TestBackgroundRefillDoesNotPreSetRadioFilling(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()

	mediaClient := repository.NewMockMediaClient()
	mediaClient.RelatedFn = func(sourceURL string, limit int) ([]string, error) {
		return []string{"https://youtube.com/watch?v=1"}, nil
	}
	mediaClient.ResolveFn = func(url string) (map[string]any, error) {
		return map[string]any{
			"title":      "Song",
			"duration":   200,
			"source_url": url,
			"media_id":   "m1",
			"id":         "row_1",
		}, nil
	}

	d.radio = usecase.NewRadioUsecase(mediaClient, d.trackRepo, d.handler.config, handlerLog, d.rdb)
	d.handler.radio = d.radio

	rm := entity.NewRoom("R1", "Test Room", "owner1")
	rm.AutoRadio = true
	tracks := []*entity.Track{{ID: "t1", Title: "Track 1", Duration: 300}}
	ps := &redisc.PlaybackState{
		IsPlaying:    true,
		RadioSeedURL: "https://youtube.com/watch?v=seed",
		LastSyncAt:   time.Now(),
	}
	storeRoomRedis(t, d, rm, tracks, ps)

	initialPs, _ := redisc.GetPlayback(ctx, d.rdb, rm.ID)
	if initialPs.RadioFilling {
		t.Fatal("RadioFilling should start as false")
	}

	d.handler.backgroundRefill(ctx, rm, rm.ID)

	finalPs, _ := redisc.GetPlayback(ctx, d.rdb, rm.ID)
	if finalPs.RadioFilling {
		t.Error("RadioFilling should be false after backgroundRefill completes")
	}

	finalTracks, _ := redisc.GetQueue(ctx, d.rdb, rm.ID)
	if len(finalTracks) != 2 {
		t.Fatalf("expected 2 tracks (1 existing + 1 radio), got %d", len(finalTracks))
	}
}

func TestBackgroundRefillHandlesRefillError(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()

	mediaClient := repository.NewMockMediaClient()
	mediaClient.RelatedFn = func(sourceURL string, limit int) ([]string, error) {
		return nil, &testRadioError{"media service unavailable"}
	}

	d.radio = usecase.NewRadioUsecase(mediaClient, d.trackRepo, d.handler.config, handlerLog, d.rdb)
	d.handler.radio = d.radio

	rm := entity.NewRoom("R1", "Test Room", "owner1")
	rm.AutoRadio = true
	tracks := []*entity.Track{{ID: "t1", Title: "Track", Duration: 300}}
	ps := &redisc.PlaybackState{
		IsPlaying:    true,
		RadioSeedURL: "https://youtube.com/watch?v=seed",
		LastSyncAt:   time.Now(),
	}
	storeRoomRedis(t, d, rm, tracks, ps)

	d.handler.backgroundRefill(ctx, rm, rm.ID)

	finalTracks, _ := redisc.GetQueue(ctx, d.rdb, rm.ID)
	if len(finalTracks) != 1 {
		t.Errorf("expected queue unchanged on error, got %d tracks", len(finalTracks))
	}
	finalPs, _ := redisc.GetPlayback(ctx, d.rdb, rm.ID)
	if finalPs.RadioFilling {
		t.Error("RadioFilling should be false after error")
	}
}

func TestBackgroundRefillEmptyCandidates(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()

	mediaClient := repository.NewMockMediaClient()
	mediaClient.RelatedFn = func(sourceURL string, limit int) ([]string, error) {
		return []string{}, nil
	}

	d.radio = usecase.NewRadioUsecase(mediaClient, d.trackRepo, d.handler.config, handlerLog, d.rdb)
	d.handler.radio = d.radio

	rm := entity.NewRoom("R1", "Test Room", "owner1")
	rm.AutoRadio = true
	tracks := []*entity.Track{{ID: "t1", Title: "Track", Duration: 300}}
	ps := &redisc.PlaybackState{
		IsPlaying:    true,
		RadioSeedURL: "https://youtube.com/watch?v=seed",
		LastSyncAt:   time.Now(),
	}
	storeRoomRedis(t, d, rm, tracks, ps)

	d.handler.backgroundRefill(ctx, rm, rm.ID)

	finalTracks, _ := redisc.GetQueue(ctx, d.rdb, rm.ID)
	if len(finalTracks) != 1 {
		t.Errorf("expected queue unchanged when no candidates, got %d tracks", len(finalTracks))
	}
	finalPs, _ := redisc.GetPlayback(ctx, d.rdb, rm.ID)
	if finalPs.RadioFilling {
		t.Error("RadioFilling should be false after empty result")
	}
}

func TestBackgroundRefillRespectsMaxDuration(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()

	mediaClient := repository.NewMockMediaClient()
	mediaClient.RelatedFn = func(sourceURL string, limit int) ([]string, error) {
		return []string{
			"https://youtube.com/watch?v=short",
			"https://youtube.com/watch?v=long",
			"https://youtube.com/watch?v=ok",
		}, nil
	}
	mediaClient.ResolveFn = func(url string) (map[string]any, error) {
		duration := float64(200)
		if url == "https://youtube.com/watch?v=long" {
			duration = float64(7200)
		}
		return map[string]any{
			"title":      "Song",
			"duration":   duration,
			"source_url": url,
			"media_id":   "media_" + url,
			"id":         "row_" + url,
		}, nil
	}

	d.radio = usecase.NewRadioUsecase(mediaClient, d.trackRepo, d.handler.config, handlerLog, d.rdb)
	d.handler.radio = d.radio

	rm := entity.NewRoom("R1", "Test Room", "owner1")
	rm.AutoRadio = true
	tracks := []*entity.Track{{ID: "t1", Title: "Track", Duration: 300}}
	ps := &redisc.PlaybackState{
		IsPlaying:    true,
		RadioSeedURL: "https://youtube.com/watch?v=seed",
		LastSyncAt:   time.Now(),
	}
	storeRoomRedis(t, d, rm, tracks, ps)

	d.handler.backgroundRefill(ctx, rm, rm.ID)

	finalTracks, _ := redisc.GetQueue(ctx, d.rdb, rm.ID)
	radioTracks := 0
	for _, tr := range finalTracks[1:] {
		if tr.AddedBy == "Radio" {
			radioTracks++
			if tr.Duration > 3600 {
				t.Errorf("radio track too long: %d seconds", tr.Duration)
			}
		}
	}
	if radioTracks != 2 {
		t.Errorf("expected 2 radio tracks (long skipped), got %d", radioTracks)
	}
}

func TestBackgroundRefillWaitsForMediaBeforePlaying(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()

	mediaClient := repository.NewMockMediaClient()
	mediaClient.RelatedFn = func(sourceURL string, limit int) ([]string, error) {
		return []string{"https://youtube.com/watch?v=1"}, nil
	}
	mediaClient.ResolveFn = func(url string) (map[string]any, error) {
		return map[string]any{
			"title":      "Song",
			"duration":   200,
			"source_url": url,
			"media_id":   "m1",
			"id":         "row_1",
		}, nil
	}

	d.radio = usecase.NewRadioUsecase(mediaClient, d.trackRepo, d.handler.config, handlerLog, d.rdb)
	d.handler.radio = d.radio

	rm := entity.NewRoom("R1", "Test Room", "owner1")
	rm.AutoRadio = true
	ps := &redisc.PlaybackState{
		IsPlaying:    false,
		RadioSeedURL: "https://youtube.com/watch?v=seed",
	}
	storeRoomRedis(t, d, rm, nil, ps)

	d.handler.backgroundRefill(ctx, rm, rm.ID)

	finalPs, _ := redisc.GetPlayback(ctx, d.rdb, rm.ID)
	// Radio picks are YouTube tracks without a playable URL yet. The room
	// clock must stay stopped instead of playing silence / starting in the
	// middle; the worker activates it once the audio is downloaded.
	if finalPs.IsPlaying {
		t.Error("expected IsPlaying false until the refilled track audio is ready")
	}
}

type testRadioError struct {
	msg string
}

func (e *testRadioError) Error() string { return e.msg }

func TestSkipThresholdMet(t *testing.T) {
	cases := []struct {
		name      string
		skips     int64
		listeners int64
		want      bool
	}{
		{"solo listener skips", 1, 1, true},
		{"empty room, no votes", 0, 0, false},
		{"one of two is not majority", 1, 2, false},
		{"two of two skip", 2, 2, true},
		{"two of three skip", 2, 3, true},
		{"three of five skip", 3, 5, true},
		{"two of five do not skip", 2, 5, false},
	}
	for _, c := range cases {
		if got := skipThresholdMet(c.skips, c.listeners); got != c.want {
			t.Errorf("%s: skipThresholdMet(%d, %d) = %v, want %v",
				c.name, c.skips, c.listeners, got, c.want)
		}
	}
}

func TestResolvePresenceID(t *testing.T) {
	cases := []struct {
		name             string
		bound, msg, addr string
		want             string
	}{
		{"jwt-bound id wins over spoofed hello", "user1", "admin", "1.2.3.4:5", "user1"},
		{"guest id passes through", "", "guest42", "1.2.3.4:5", "guest42"},
		{"anonymous falls back to conn addr", "", "", "1.2.3.4:5", "anon:1.2.3.4:5"},
	}
	for _, c := range cases {
		if got := resolvePresenceID(c.bound, c.msg, c.addr); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// boundConn fakes a websocket connection for handler unit tests: production
// code only uses it as a ConnectionManager map key here, never touching the
// network.
func boundConn(d *handlerDeps, roomID, userID string) *websocket.Conn {
	conn := &websocket.Conn{}
	d.manager.Connect(roomID, conn)
	if userID != "" {
		d.manager.BindUser(roomID, conn, userID)
	}
	return conn
}

func TestPlainRoomSeekGatedToControllers(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()
	plain := entity.NewRoom("P2", "Plain", "owner1")
	d.roomRepo.Save(plain)
	d.userRepo.Users["owner1"] = &entity.User{ID: "owner1", Username: "owner"}
	d.userRepo.Users["intruder"] = &entity.User{ID: "intruder", Username: "mallory"}
	storeRoomRedis(t, d, plain,
		[]*entity.Track{{ID: "t1", Title: "A"}},
		&redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true})

	seek := map[string]any{"action": "seek", "position": float64(42)}
	d.handler.handleSeek(ctx, plain, boundConn(d, "P2", "intruder"), seek, "P2")
	if ps, _ := redisc.GetPlayback(ctx, d.rdb, "P2"); ps.Position == 42 {
		t.Fatal("intruder seek must not move room position")
	}

	d.handler.handleSeek(ctx, plain, boundConn(d, "P2", "owner1"), seek, "P2")
	if ps, _ := redisc.GetPlayback(ctx, d.rdb, "P2"); ps.Position != 42 {
		t.Fatalf("owner seek must move room position, got %v", ps.Position)
	}
}

// Regression: handleNext used to call EnsureRoomMedia synchronously inside the
// WebSocket read loop, freezing the room (and a downloading worker tick
// freezing every room) for the whole media download. Switching to a track
// whose audio is not cached must return immediately and hold the clock.
func TestHandleNextDoesNotRunMediaDownloadSynchronously(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()
	roomID := "NEXTASYNC"
	rm := entity.NewRoom(roomID, "Test", "owner1")
	tracks := []*entity.Track{
		{ID: "t1", URL: "/api/music/t1", Duration: 100},
		{ID: "t2", Source: entity.TrackSourceZvuk, MediaID: "m2", Duration: 100},
	}
	storeRoomRedis(t, d, rm, tracks, &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true, LastSyncAt: time.Now()})

	ensureCalled := false
	d.mediaClient.EnsureFn = func(items []map[string]any) ([]string, error) {
		ensureCalled = true
		return nil, nil
	}

	done := make(chan struct{})
	go func() {
		d.handler.handleNext(ctx, rm, nil, map[string]any{"action": "next"}, roomID)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handleNext blocked on media download")
	}
	if ensureCalled {
		t.Fatal("handleNext must not download media synchronously; the worker does it in the background")
	}
	ps, _ := redisc.GetPlayback(ctx, d.rdb, roomID)
	if ps.IsPlaying || ps.Position != 0 {
		t.Fatalf("next track without audio URL must be held at 0, got %+v", ps)
	}

	// When the media worker stamps the URL, Activate starts the track at 0.
	q, _ := redisc.GetQueue(ctx, d.rdb, roomID)
	q[0].URL = "/api/music/m2"
	redisc.SetQueueAt(ctx, d.rdb, roomID, 0, q[0])
	if !d.handler.playback.Activate(ctx, roomID) {
		t.Fatal("expected Activate to start the loaded next track")
	}
	ps, _ = redisc.GetPlayback(ctx, d.rdb, roomID)
	if !ps.IsPlaying || ps.Elapsed(time.Now()) > 1 {
		t.Fatalf("expected playback to start at 0 once ready, got %+v elapsed=%v", ps, ps.Elapsed(time.Now()))
	}
}

// Controller "next" carrying the current track id is idempotent too: a
// double-click with the same id cannot skip two tracks.
func TestHandleNextWithTrackIDIsIdempotent(t *testing.T) {
	d := setupHandler(t)
	ctx := context.Background()
	roomID := "WSNEXT"
	rm := entity.NewRoom(roomID, "Next", "owner1")
	tracks := []*entity.Track{
		{ID: "t1", URL: "/api/music/t1"},
		{ID: "t2", URL: "/api/music/t2"},
		{ID: "t3", URL: "/api/music/t3"},
	}
	storeRoomRedis(t, d, rm, tracks, &redisc.PlaybackState{CurrentIndex: 0, IsPlaying: true, LastSyncAt: time.Now()})
	msg := map[string]any{"action": "next", "track_id": "t1"}

	d.handler.handleNext(ctx, rm, nil, msg, roomID)
	d.handler.handleNext(ctx, rm, nil, msg, roomID)

	q, _ := redisc.GetQueue(ctx, d.rdb, roomID)
	if len(q) != 2 || q[0].ID != "t2" || q[1].ID != "t3" {
		t.Fatalf("expected exactly one advance to [t2 t3], got %+v", q)
	}
}
