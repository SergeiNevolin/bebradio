package http

import (
	"context"
	"testing"
	"time"

	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
)

// Regression for the "zvuk starts with lag" report: an external track is
// enqueued without an audio URL. The shared clock must stay stopped at 0
// while the media cache downloads it, and only start (from 0) once ready.
func TestEnqueueExternalTrackHoldsClockUntilAudioReady(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "z@test.com", "zuser", "pass123")
	roomID := createRoomForQueue(t, d, token, "Zvuk Room")
	d.media.ResolveFn = func(url string) (map[string]any, error) {
		return map[string]any{
			"id": "z1", "media_id": "media_z1", "title": "Zvuk Song", "artist": "A",
			"duration": float64(200), "source_url": url,
		}, nil
	}

	qw := postQueue(t, d, roomID, token, map[string]string{"url": "https://zvuk.com/track/42"})
	if qw.Code != 200 {
		t.Fatalf("expected 200 adding zvuk track, got %d: %s", qw.Code, qw.Body.String())
	}

	ctx := context.Background()
	ps, _ := redisc.GetPlayback(ctx, d.server.rdb, roomID)
	if ps == nil || ps.IsPlaying || ps.Position != 0 || ps.CurrentIndex != 0 {
		t.Fatalf("clock must be held at 0 while the audio URL is unknown, got %+v", ps)
	}
	tracks, _ := redisc.GetQueue(ctx, d.server.rdb, roomID)
	if len(tracks) != 1 || tracks[0].URL != "" {
		t.Fatalf("expected one queued track without URL, got %+v", tracks)
	}

	// The media cache finishes the download and stamps the playable URL.
	if !d.mediaUC.EnsureRoomMedia(ctx, roomID) {
		t.Fatal("expected EnsureRoomMedia to stamp the resolved URL")
	}
	tracks, _ = redisc.GetQueue(ctx, d.server.rdb, roomID)
	if tracks[0].URL != "/api/music/media_z1" {
		t.Fatalf("expected stamped URL, got %q", tracks[0].URL)
	}
	// Still stopped: the worker's Activate is what starts the clock.
	if ps, _ := redisc.GetPlayback(ctx, d.server.rdb, roomID); ps.IsPlaying {
		t.Fatal("URL stamp alone must not start the clock before Activate")
	}
	if !d.playback.Activate(ctx, roomID) {
		t.Fatal("expected Activate to start the now-playable track")
	}
	ps, _ = redisc.GetPlayback(ctx, d.server.rdb, roomID)
	if !ps.IsPlaying {
		t.Fatal("expected playing after activation")
	}
	if elapsed := ps.Elapsed(time.Now()); elapsed > 1 {
		t.Fatalf("track must start from 0, not from the download duration; elapsed=%v", elapsed)
	}
}

// A library upload already has a playable URL, so the first track starts
// immediately (no regression for the regular flow).
func TestEnqueueLibraryTrackStartsClockImmediately(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "l@test.com", "luser", "pass123")
	d.trackRepo.Create(readyUpload("lib1", userIDFromToken(token), "media111"))
	roomID := createRoomForQueue(t, d, token, "Library Room")

	qw := postQueue(t, d, roomID, token, map[string]string{"track_id": "lib1"})
	if qw.Code != 200 {
		t.Fatalf("expected 200 adding library track, got %d: %s", qw.Code, qw.Body.String())
	}
	ps, _ := redisc.GetPlayback(context.Background(), d.server.rdb, roomID)
	if ps == nil || !ps.IsPlaying || ps.Position != 0 || ps.CurrentIndex != 0 {
		t.Fatalf("ready library track must start immediately at 0, got %+v", ps)
	}
}

// Appending another track while something is playing must not re-anchor or
// restart the room clock for everybody (the old enqueue path wrote a whole
// playback snapshot back).
func TestEnqueueWhilePlayingDoesNotResetClock(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "p@test.com", "puser", "pass123")
	d.trackRepo.Create(readyUpload("lib1", userIDFromToken(token), "media111"))
	roomID := createRoomForQueue(t, d, token, "Playing Room")

	if qw := postQueue(t, d, roomID, token, map[string]string{"track_id": "lib1"}); qw.Code != 200 {
		t.Fatalf("expected 200 adding first track, got %d", qw.Code)
	}
	ctx := context.Background()
	before, _ := redisc.GetPlayback(ctx, d.server.rdb, roomID)
	// Pretend the clock has been running for a few seconds.
	before.LastSyncAt = before.LastSyncAt.Add(-3 * time.Second)
	redisc.SetPlaybackField(ctx, d.server.rdb, roomID, "last_sync_at", before.LastSyncAt.Format(time.RFC3339Nano))

	d.media.ResolveFn = func(url string) (map[string]any, error) {
		return map[string]any{
			"id": "z2", "media_id": "media_z2", "title": "Next", "duration": float64(100), "source_url": url,
		}, nil
	}
	if qw := postQueue(t, d, roomID, token, map[string]string{"url": "https://zvuk.com/track/43"}); qw.Code != 200 {
		t.Fatalf("expected 200 adding second track, got %d: %s", qw.Code, qw.Body.String())
	}
	after, _ := redisc.GetPlayback(ctx, d.server.rdb, roomID)
	if !after.IsPlaying || after.CurrentIndex != 0 || after.Position != before.Position {
		t.Fatalf("enqueue must not change the running clock, before=%+v after=%+v", before, after)
	}
	if !after.LastSyncAt.Equal(before.LastSyncAt) {
		t.Fatalf("enqueue must not re-anchor the running clock: before=%v after=%v", before.LastSyncAt, after.LastSyncAt)
	}
}
