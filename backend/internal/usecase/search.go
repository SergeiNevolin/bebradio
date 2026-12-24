package usecase

import (
	"errors"
	"log/slog"

	"github.com/bebradio/backend-go/internal/config"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/domain/repository"
)

var ErrUnsupportedSearchSource = errors.New("unsupported search source")

type SearchUsecase struct {
	mediaClient repository.MediaClient
	config      *config.Config
	log         *slog.Logger
}

func NewSearchUsecase(mediaClient repository.MediaClient, config *config.Config, log *slog.Logger) *SearchUsecase {
	return &SearchUsecase{mediaClient: mediaClient, config: config, log: log}
}

func (uc *SearchUsecase) Search(source, query string, limit int) ([]map[string]any, error) {
	if source == "" {
		source = entity.TrackSourceYouTube
	}
	switch source {
	case entity.TrackSourceYouTube, entity.TrackSourceSoundCloud, entity.TrackSourceZvuk:
	default:
		return nil, ErrUnsupportedSearchSource
	}
	if limit <= 0 || limit > 20 {
		limit = 5
	}
	return uc.mediaClient.Search(source, query, limit)
}

func (uc *SearchUsecase) SearchYouTube(query string, limit int) ([]map[string]any, error) {
	return uc.Search(entity.TrackSourceYouTube, query, limit)
}
