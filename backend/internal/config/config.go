package config

import (
	"os"
	"strconv"
	"strings"
)

type Config struct {
	DatabaseURL     string
	SecretKey       string
	MusicServiceURL string
	RedisURL        string
	CORSOrigins     []string

	JWTAccessMinutes     int  // access-токен: короткий, ротируется через /api/auth/refresh
	JWTRefreshDays       int  // refresh-кука: долгоживущая (дни)
	RoomTokenExpireHours int  // токены доступа в комнату по ссылке (room_access)
	AuthCookieSecure     bool // флаг Secure для refresh-куки (true на https)

	MaxDuration     int
	MaxChatMessages int

	AutoAdvanceInterval float64
	AutoAdvanceGrace    float64

	RadioRefillAt int
	RadioBatch    int

	// Idle rooms (no listeners, empty queue, paused) older than this are
	// evicted from Redis; queues persist in Postgres and rehydrate on visit.
	RoomIdleHours int

	RateLimitSearch int
	RateLimitQueue  int
	RateLimitWindow int

	MashupUserQuota    int
	MashupMaxSize      int64
	MashupCoverMaxSize int64
	RateLimitUpload    int

	AdminUsername string

	Port string
}

func Load() *Config {
	return &Config{
		DatabaseURL:     getEnv("DATABASE_URL", "postgresql://postgres:postgres@localhost:5432/bebradio"),
		SecretKey:       getEnv("SECRET_KEY", "bebradio-secret-key-change-in-production"),
		MusicServiceURL: getEnvWithFallback("MUSIC_SERVICE_URL", "MEDIA_SERVICE_URL", "http://127.0.0.1:8100"),
		RedisURL:        getEnv("REDIS_URL", "redis://localhost:6379"),
		CORSOrigins:     strings.Split(getEnv("CORS_ORIGINS", "http://localhost:3000"), ","),

		JWTAccessMinutes:     getEnvInt("JWT_ACCESS_EXPIRE_MINUTES", 15),
		JWTRefreshDays:       getEnvInt("JWT_REFRESH_EXPIRE_DAYS", 30),
		RoomTokenExpireHours: getEnvInt("ROOM_TOKEN_EXPIRE_HOURS", getEnvInt("JWT_EXPIRE_HOURS", 72)),
		AuthCookieSecure:     getEnvBool("AUTH_COOKIE_SECURE", false),
		MaxDuration:          getEnvInt("MAX_DURATION", 3600),
		MaxChatMessages:      100,

		// The worker tick is the ONLY thing that advances a finished track:
		// playback never depends on a client being connected or reporting its
		// own end. Tick often enough for a tight hand-off; the small grace
		// lets the tail of the real audio file finish (provider durations are
		// rounded) without making everybody wait seconds between tracks.
		AutoAdvanceInterval: 0.25,
		AutoAdvanceGrace:    0.5,

		RadioRefillAt: getEnvInt("RADIO_REFILL_AT", 1),
		RadioBatch:    getEnvInt("RADIO_BATCH", 3),

		RoomIdleHours: getEnvInt("ROOM_IDLE_TTL_HOURS", 24),

		RateLimitSearch: getEnvInt("RATE_LIMIT_SEARCH", 15),
		RateLimitQueue:  getEnvInt("RATE_LIMIT_QUEUE", 10),
		RateLimitWindow: getEnvInt("RATE_LIMIT_WINDOW", 60),

		MashupUserQuota:    getEnvInt("MASHUP_USER_QUOTA", 20),
		MashupMaxSize:      int64(getEnvInt("MASHUP_MAX_SIZE", 60*1024*1024)),
		MashupCoverMaxSize: int64(getEnvInt("MASHUP_COVER_MAX_SIZE", 5*1024*1024)),
		RateLimitUpload:    getEnvInt("RATE_LIMIT_UPLOAD", 5),

		AdminUsername: getEnv("ADMIN_USERNAME", ""),

		Port: getEnv("PORT", "8000"),
	}
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvWithFallback(key, fallbackKey, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	if v := os.Getenv(fallbackKey); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if i, err := strconv.Atoi(v); err == nil {
			return i
		}
	}
	return fallback
}

func getEnvBool(key string, fallback bool) bool {
	if v := os.Getenv(key); v != "" {
		if b, err := strconv.ParseBool(v); err == nil {
			return b
		}
	}
	return fallback
}
