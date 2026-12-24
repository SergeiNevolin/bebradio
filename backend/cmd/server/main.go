package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/bebradio/backend-go/internal/config"
	httpDeliv "github.com/bebradio/backend-go/internal/delivery/http"
	"github.com/bebradio/backend-go/internal/delivery/ws"
	"github.com/bebradio/backend-go/internal/domain/repository"
	"github.com/bebradio/backend-go/internal/infrastructure/auth"
	"github.com/bebradio/backend-go/internal/infrastructure/media"
	"github.com/bebradio/backend-go/internal/infrastructure/postgres"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/bebradio/backend-go/internal/infrastructure/worker"
	"github.com/bebradio/backend-go/internal/usecase"
	"github.com/go-chi/chi/v5"
	"github.com/gorilla/websocket"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(log)

	cfg := config.Load()
	log.Info("starting bebradio backend", "port", cfg.Port)

	db, err := postgres.New(cfg.DatabaseURL, log)
	if err != nil {
		log.Error("failed to connect to database", "error", err)
		os.Exit(1)
	}
	defer db.Close()

	if err := db.Migrate(); err != nil {
		log.Error("failed to run migrations", "error", err)
		os.Exit(1)
	}

	rdb, err := redisc.NewClient(cfg.RedisURL)
	if err != nil {
		log.Error("failed to connect to redis", "error", err)
		os.Exit(1)
	}
	defer rdb.Close()

	authService := auth.New(cfg.SecretKey, cfg.RoomTokenExpireHours, cfg.JWTAccessMinutes, cfg.JWTRefreshDays)
	mediaSvc := media.NewClient(cfg.MusicServiceURL)

	userRepo := postgres.NewUserRepo(db.Pool)
	roomRepo := postgres.NewRoomRepo(db.Pool)
	streamRepo := postgres.NewStreamRepo(db.Pool)
	sessionRepo := postgres.NewSessionRepo(db.Pool)
	trackRepo := postgres.NewTrackRepo(db.Pool)

	if cfg.AdminUsername != "" {
		hasAdmin, err := userRepo.HasAdmin()
		if err != nil {
			log.Error("failed to check admin status", "error", err)
		} else if !hasAdmin {
			user, err := userRepo.FindByUsername(cfg.AdminUsername)
			if err != nil {
				log.Warn("ADMIN_USERNAME user not found, skipping admin assignment", "username", cfg.AdminUsername)
			} else {
				if err := userRepo.SetRole(user.ID, "admin"); err != nil {
					log.Error("failed to assign admin role", "error", err)
				} else {
					log.Info("admin role assigned", "username", cfg.AdminUsername, "user_id", user.ID)
				}
			}
		}
	}

	var mediaClient repository.MediaClient = mediaSvc

	authUC := usecase.NewAuthUsecase(userRepo, authService, log)
	roomUC := usecase.NewRoomUsecase(roomRepo, userRepo, mediaClient, authService, log, rdb, sessionRepo)
	streamUC := usecase.NewStreamUsecase(streamRepo, sessionRepo, userRepo, log, rdb)
	userUC := usecase.NewUserUsecase(userRepo, log)
	searchUC := usecase.NewSearchUsecase(mediaClient, cfg, log)
	mediaUC := usecase.NewMediaUsecase(mediaClient, cfg, log, rdb)
	trackUC := usecase.NewTrackUsecase(trackRepo, mediaClient, cfg, log)
	playbackUC := usecase.NewPlaybackUsecase(rdb, log)
	chatUC := usecase.NewChatUsecase(roomRepo, log, rdb, sessionRepo)
	radioUC := usecase.NewRadioUsecase(mediaClient, trackRepo, cfg, log, rdb)
	mashupRefiller := usecase.NewMashupRadioRefiller(trackRepo, cfg, log, rdb)

	// Re-poll any track left "processing" by a previous run.
	go trackUC.ResumeProcessing()

	connManager := ws.NewConnectionManager(log)
	wsHandler := ws.NewHandler(connManager, roomUC, playbackUC, chatUC, radioUC, mediaUC, cfg, rdb, log, streamUC)

	httpServer := httpDeliv.NewServer(cfg, log, authUC, roomUC, userUC, searchUC, mediaUC, playbackUC, trackUC, connManager, rdb, streamUC)

	// Add WebSocket endpoint to the HTTP server's router
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}
	roomWS := func(w http.ResponseWriter, r *http.Request) {
		roomID := chi.URLParam(r, "roomID")
		access := r.URL.Query().Get("access")

		var userID string
		// Browsers cannot set headers on a WebSocket upgrade, so the SPA
		// passes its short-lived access token as ?token= (same practice as
		// the room ?access= token already in the query). Header stays as a
		// fallback for non-browser clients.
		token := r.URL.Query().Get("token")
		if token == "" {
			if auth := r.Header.Get("Authorization"); auth != "" {
				token = strings.TrimPrefix(auth, "Bearer ")
			}
		}
		if token != "" {
			if uid, err := authService.DecodeToken(token); err == nil {
				userID = uid
			}
		}

		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Error("websocket upgrade failed", "error", err)
			return
		}

		wsHandler.HandleWebSocket(conn, roomID, access, userID)
	}
	httpServer.Router.Get("/ws/rooms/{roomID}", roomWS)
	httpServer.Router.Get("/ws/{roomID}", roomWS) // legacy path

	httpServer.Router.Get("/ws/streams/{streamID}", func(w http.ResponseWriter, r *http.Request) {
		streamID := chi.URLParam(r, "streamID")
		var userID string
		token := r.URL.Query().Get("token")
		if token == "" {
			if auth := r.Header.Get("Authorization"); auth != "" {
				token = strings.TrimPrefix(auth, "Bearer ")
			}
		}
		if token != "" {
			if uid, err := authService.DecodeToken(token); err == nil {
				userID = uid
			}
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			log.Error("websocket upgrade failed", "error", err)
			return
		}
		wsHandler.HandleStreamWebSocket(conn, streamID, userID)
	})

	// Start background workers
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	autoAdvance := worker.NewAutoAdvance(roomUC, playbackUC, mediaUC, radioUC, connManager, cfg, rdb, log, streamUC, mashupRefiller)
	go autoAdvance.Run(ctx)

	// HTTP server
	srv := &http.Server{
		Addr:         ":" + cfg.Port,
		Handler:      httpServer.Router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	// Graceful shutdown
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)

	go func() {
		log.Info("server listening", "port", cfg.Port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("server error", "error", err)
			os.Exit(1)
		}
	}()

	<-sigCh
	log.Info("shutting down...")

	cancel()

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer shutdownCancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Error("shutdown error", "error", err)
	}

	log.Info("server stopped")
}
