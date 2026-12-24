package redisc

import (
	"context"
	"time"

	"github.com/bebradio/backend-go/internal/pkg/id"
	"github.com/redis/go-redis/v9"
)

// SessionLockKey is the Redis key of the short-lived mutex that serializes
// playback-state mutations for one session. It lives next to the other
// session keys, so DeleteSession removes it together with the session.
func SessionLockKey(session any) string {
	return SessionKey(session, "lock")
}

var unlockScript = redis.NewScript(`
if redis.call("get", KEYS[1]) == ARGV[1] then
	return redis.call("del", KEYS[1])
end
return 0
`)

// AcquireSessionLock takes the per-session mutex. Every read-modify-write of
// the queue / playback hash must run under it: WebSocket handlers, the
// auto-advance worker and HTTP enqueue/refill requests all touch the same
// state concurrently.
//
// The lock is released by the returned function, which only deletes the key
// while it still holds this caller's token (so an expired lock can never be
// released by its former owner). Operations under the lock are pure Redis
// calls and finish in milliseconds, so a short TTL is plenty. Waiting is
// bounded by timeout.
func AcquireSessionLock(ctx context.Context, rdb *redis.Client, session any, ttl, timeout time.Duration) (func(), bool) {
	if ttl <= 0 {
		ttl = 3 * time.Second
	}
	if timeout <= 0 {
		timeout = ttl
	}
	key := SessionLockKey(session)
	token := id.NewHex(16)
	deadline := time.Now().Add(timeout)

	for {
		ok, err := rdb.SetNX(ctx, key, token, ttl).Result()
		if err == nil && ok {
			return func() {
				// Release with a fresh context so a canceled request cannot
				// leave the lock behind until its TTL expires.
				releaseCtx, cancel := context.WithTimeout(context.Background(), time.Second)
				defer cancel()
				unlockScript.Run(releaseCtx, rdb, []string{key}, token)
			}, true
		}
		if ctx.Err() != nil || time.Now().After(deadline) {
			return nil, false
		}
		select {
		case <-ctx.Done():
			return nil, false
		case <-time.After(5 * time.Millisecond):
		}
	}
}
