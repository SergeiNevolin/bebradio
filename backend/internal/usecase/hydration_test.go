package usecase

import (
	"context"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/domain/repository"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/redis/go-redis/v9"
)

// Rehydrating a room from Postgres must not trust audio URLs that were saved
// while the media cache still existed: S3 objects expire. External URLs are
// cleared so the worker re-ensures them; uploads keep their derived URL. A
// minimal playback state is restored so the worker can pick the room up.
func TestRoomHydrationClearsStaleExternalURLsAndRestoresPlayback(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, _, err := uc.CreateRoom(ctx, "Hydrate Room", "owner1", "")
	if err != nil {
		t.Fatal(err)
	}
	roomRepo.Tracks[rm.ID] = []*entity.Track{
		{
			ID: "ext1", Source: entity.TrackSourceZvuk, MediaID: "m1", Duration: 100,
			URL: "/api/music/m1", LocalPath: "m1.m4a", SourceURL: "https://zvuk.com/track/1",
			Status: entity.TrackStatusReady,
		},
		{
			ID: "lib1", Source: entity.TrackSourceUpload, MediaID: "m2", Duration: 100,
			Status: entity.TrackStatusReady,
		},
	}

	if _, err := uc.GetOrLoadRoom(ctx, rm.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	q, _ := redisc.GetQueue(ctx, rdb, rm.ID)
	if len(q) != 2 {
		t.Fatalf("expected 2 hydrated tracks, got %d", len(q))
	}
	if q[0].URL != "" || q[0].LocalPath != "" {
		t.Fatalf("stale external URL must be cleared on hydration: %+v", q[0])
	}
	if q[0].MediaID != "m1" || q[0].SourceURL == "" {
		t.Fatalf("media identity must be kept for re-ensure: %+v", q[0])
	}
	if q[1].URL != "" || q[1].StreamURL() != "/api/tracks/lib1/audio" {
		t.Fatalf("library upload must keep its derived URL: %+v", q[1])
	}
	ps, _ := redisc.GetPlayback(ctx, rdb, rm.ID)
	if ps == nil {
		t.Fatal("playback state must be restored so the worker starts the hydrated current track")
	}
	if ps.IsPlaying {
		t.Fatal("restored state must start stopped; the worker activates the track once playable")
	}
}

// A hydrated room whose first track is a ready upload is activated by the
// worker from the beginning (not from some stale position).
func TestRoomHydrationPlayableFirstTrackStartsFromZero(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)
	playback := NewPlaybackUsecase(rdb)

	rm, _, err := uc.CreateRoom(ctx, "Hydrate Ready", "owner1", "")
	if err != nil {
		t.Fatal(err)
	}
	roomRepo.Tracks[rm.ID] = []*entity.Track{
		{ID: "lib1", Source: entity.TrackSourceUpload, MediaID: "m2", Duration: 100, Status: entity.TrackStatusReady},
	}
	if _, err := uc.GetOrLoadRoom(ctx, rm.ID); err != nil {
		t.Fatal(err)
	}
	if !playback.Activate(ctx, rm.ID) {
		t.Fatal("expected the hydrated ready track to be activatable")
	}
	ps, _ := redisc.GetPlayback(ctx, rdb, rm.ID)
	if !ps.IsPlaying || ps.Position != 0 {
		t.Fatalf("expected playing from the beginning, got %+v", ps)
	}
}
