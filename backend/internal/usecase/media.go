package usecase

import (
	"context"
	"log/slog"
	"time"

	"github.com/bebradio/backend-go/internal/config"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/domain/repository"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/redis/go-redis/v9"
)

type MediaUsecase struct {
	mediaClient repository.MediaClient
	config      *config.Config
	log         *slog.Logger
	rdb         *redis.Client
}

func NewMediaUsecase(mediaClient repository.MediaClient, config *config.Config, log *slog.Logger, rdb *redis.Client) *MediaUsecase {
	return &MediaUsecase{mediaClient: mediaClient, config: config, log: log, rdb: rdb}
}

func (uc *MediaUsecase) FetchTrack(url string) (map[string]any, error) {
	return uc.mediaClient.Resolve(url)
}

func (uc *MediaUsecase) EnsureMedia(items []map[string]any) ([]string, error) {
	return uc.mediaClient.Ensure(items)
}

func (uc *MediaUsecase) EnsureTrackReady(track *entity.Track) bool {
	if track == nil || track.MediaID == "" {
		return false
	}
	ready, err := uc.mediaClient.Ensure([]map[string]any{
		{"media_id": track.MediaID, "source_url": track.SourceURL},
	})
	if err != nil {
		return false
	}
	for _, id := range ready {
		if id == track.MediaID {
			if track.URL == "" {
				track.LocalPath = track.MediaID + ".m4a"
				track.URL = "/api/music/" + track.MediaID
				return true
			}
			return false
		}
	}
	return false
}

type mediaPendingItem struct {
	id        string
	mediaID   string
	sourceURL string
}

// pendingMedia lists the current and next queue tracks that still need their
// audio downloaded. Only non-library sources (youtube, soundcloud, zvuk) need
// Ensure(); uploads are served locally and always have a URL.
func (uc *MediaUsecase) pendingMedia(ctx context.Context, session any) []mediaPendingItem {
	tracks, _ := redisc.GetQueue(ctx, uc.rdb, session)
	ps, _ := redisc.GetPlayback(ctx, uc.rdb, session)
	if ps == nil || len(tracks) == 0 {
		return nil
	}
	var pending []mediaPendingItem
	for _, idx := range []int{ps.CurrentIndex, ps.CurrentIndex + 1} {
		if idx < 0 || idx >= len(tracks) {
			continue
		}
		t := tracks[idx]
		if entity.IsLibrarySource(t.Source) || t.MediaID == "" || t.URL != "" {
			continue
		}
		pending = append(pending, mediaPendingItem{id: t.ID, mediaID: t.MediaID, sourceURL: t.SourceURL})
	}
	return pending
}

// HasPendingMedia is a cheap read used by the worker before spawning a
// background download.
func (uc *MediaUsecase) HasPendingMedia(ctx context.Context, session any) bool {
	return len(uc.pendingMedia(ctx, session)) > 0
}

// EnsureRoomMedia makes sure the current and the next track have their audio
// cached so playback never has to wait for a download at the transition.
//
// The Ensure call does network I/O and must only run in a background
// goroutine — never on a WebSocket read loop or the worker tick, which used to
// freeze the whole room/worker for the duration of the download.
func (uc *MediaUsecase) EnsureRoomMedia(ctx context.Context, session any) bool {
	pending := uc.pendingMedia(ctx, session)
	if len(pending) == 0 {
		return false
	}

	items := make([]map[string]any, 0, len(pending))
	for _, p := range pending {
		items = append(items, map[string]any{"media_id": p.mediaID, "source_url": p.sourceURL})
	}
	ready, err := uc.mediaClient.Ensure(items)
	if err != nil {
		return false
	}

	readySet := make(map[string]bool, len(ready))
	for _, id := range ready {
		readySet[id] = true
	}

	// The queue may have changed (skip/remove/append) while Ensure() was in
	// flight — it does network I/O. Never write back a stale snapshot: take
	// the session lock, re-read the queue and stamp resolved URLs only onto
	// tracks with the same ID that are still queued (their index may have
	// shifted because a track before them was removed). Anything else is
	// retried on a later tick.
	unlock, ok := redisc.AcquireSessionLock(ctx, uc.rdb, session, 3*time.Second, 3*time.Second)
	if !ok {
		return false
	}
	defer unlock()

	fresh, _ := redisc.GetQueue(ctx, uc.rdb, session)
	changed := false
	for _, p := range pending {
		if !readySet[p.mediaID] {
			continue
		}
		idx := -1
		for i, t := range fresh {
			if t.ID == p.id {
				idx = i
				break
			}
		}
		if idx < 0 || fresh[idx].URL != "" {
			continue
		}
		fresh[idx].LocalPath = p.mediaID + ".m4a"
		fresh[idx].URL = "/api/music/" + p.mediaID
		if err := redisc.SetQueueAt(ctx, uc.rdb, session, idx, fresh[idx]); err != nil {
			continue
		}
		changed = true
	}
	return changed
}

func (uc *MediaUsecase) FetchSubtitles(mediaID, lang string) (map[string]any, error) {
	return uc.mediaClient.MediaCaptions(mediaID, lang)
}

func (uc *MediaUsecase) StreamContent(mediaID, rangeHeader string) (int64, string, []byte, error) {
	return uc.mediaClient.Content(mediaID, rangeHeader)
}

func (uc *MediaUsecase) UpdateReferences(mediaIDs []string) error {
	return uc.mediaClient.UpdateReferences(mediaIDs)
}
