package redisc

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestApplyVoteLikeIsIdempotentPerUser(t *testing.T) {
	ve := &VoteEntry{}
	ve.ApplyVote("u1", 1)
	ve.ApplyVote("u1", 1)
	ve.ApplyVote("u1", 1)
	if got := ve.LikeCount(); got != 1 {
		t.Errorf("one user liking 3 times: expected 1 like, got %d", got)
	}
}

func TestApplyVoteRetract(t *testing.T) {
	ve := &VoteEntry{}
	ve.ApplyVote("u1", 1)
	ve.ApplyVote("u1", 0)
	if got := ve.LikeCount(); got != 0 {
		t.Errorf("after retract: expected 0 likes, got %d", got)
	}
	if got := ve.DislikeCount(); got != 0 {
		t.Errorf("after retract: expected 0 dislikes, got %d", got)
	}
}

func TestApplyVoteSwitchSides(t *testing.T) {
	ve := &VoteEntry{}
	ve.ApplyVote("u1", 1)
	ve.ApplyVote("u1", -1)
	if got := ve.LikeCount(); got != 0 {
		t.Errorf("after switch to dislike: expected 0 likes, got %d", got)
	}
	if got := ve.DislikeCount(); got != 1 {
		t.Errorf("after switch to dislike: expected 1 dislike, got %d", got)
	}

	ve.ApplyVote("u1", 1)
	if got := ve.LikeCount(); got != 1 {
		t.Errorf("after switch back to like: expected 1 like, got %d", got)
	}
	if got := ve.DislikeCount(); got != 0 {
		t.Errorf("after switch back to like: expected 0 dislikes, got %d", got)
	}
}

func TestApplyVoteMultipleUsers(t *testing.T) {
	ve := &VoteEntry{}
	ve.ApplyVote("u1", 1)
	ve.ApplyVote("u2", 1)
	ve.ApplyVote("u3", -1)
	if got := ve.LikeCount(); got != 2 {
		t.Errorf("expected 2 likes, got %d", got)
	}
	if got := ve.DislikeCount(); got != 1 {
		t.Errorf("expected 1 dislike, got %d", got)
	}
}

func TestApplyVoteDislikeIsIdempotentPerUser(t *testing.T) {
	ve := &VoteEntry{}
	ve.ApplyVote("u1", -1)
	ve.ApplyVote("u1", -1)
	if got := ve.DislikeCount(); got != 1 {
		t.Errorf("one user disliking twice: expected 1 dislike, got %d", got)
	}
}

func TestLikeCountIncludesLegacyBase(t *testing.T) {
	ve := &VoteEntry{Likes: 3}
	ve.ApplyVote("u1", 1)
	if got := ve.LikeCount(); got != 4 {
		t.Errorf("expected legacy 3 + 1 per-user = 4, got %d", got)
	}
}

func TestElapsedStopsWhenClockNotRunning(t *testing.T) {
	now := time.Now()
	ps := &PlaybackState{Position: 12, IsPlaying: false, LastSyncAt: now.Add(-time.Hour)}
	if got := ps.Elapsed(now); got != 12 {
		t.Errorf("paused clock must not advance: got %v, want 12", got)
	}
	ps.IsPlaying = true
	ps.LastSyncAt = now.Add(time.Hour)
	if got := ps.Elapsed(now); got != 12 {
		t.Errorf("clock anchored in the future must not go backwards: got %v", got)
	}
	ps.LastSyncAt = now.Add(-5 * time.Second)
	if got := ps.Elapsed(now); got < 16.9 || got > 17.1 {
		t.Errorf("running clock must add elapsed time: got %v, want ~17", got)
	}
	// A zero anchor (legacy state) means "no time passed", not year 1.
	legacy := &PlaybackState{Position: 3, IsPlaying: true}
	if got := legacy.Elapsed(now); got != 3 {
		t.Errorf("zero anchor must not add time: got %v, want 3", got)
	}
}

// radio_filling is a single-flight marker independent of the playback clock:
// a concurrent playback write must not clear it, and claim/clear is atomic.
func TestRadioFillingSurvivesPlaybackWrites(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()
	session := "ROOMFILL"

	if !ClaimRadioFilling(ctx, rdb, session) {
		t.Fatal("expected first claim to succeed")
	}
	if ClaimRadioFilling(ctx, rdb, session) {
		t.Fatal("second concurrent claim must fail")
	}
	if err := SetPlayback(ctx, rdb, session, &PlaybackState{IsPlaying: true, LastSyncAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	ps, _ := GetPlayback(ctx, rdb, session)
	if !ps.RadioFilling {
		t.Fatal("playback write must not clear the radio filling marker")
	}
	if err := ClearRadioFilling(ctx, rdb, session); err != nil {
		t.Fatal(err)
	}
	ps, _ = GetPlayback(ctx, rdb, session)
	if ps.RadioFilling {
		t.Fatal("expected filling marker cleared")
	}
}

func TestSessionLockSerializes(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	unlock, ok := AcquireSessionLock(ctx, rdb, "LOCKED", time.Second, time.Second)
	if !ok {
		t.Fatal("expected to acquire the lock")
	}
	done := make(chan bool, 1)
	go func() {
		u2, ok := AcquireSessionLock(ctx, rdb, "LOCKED", time.Second, 200*time.Millisecond)
		if ok {
			u2()
		}
		done <- ok
	}()
	if <-done {
		t.Fatal("lock must not be acquired while held")
	}
	unlock()
	u3, ok := AcquireSessionLock(ctx, rdb, "LOCKED", time.Second, time.Second)
	if !ok {
		t.Fatal("expected to acquire the lock after release")
	}
	u3()
}

// Regression: a state hash saved by the old version contains radio_filling="0"
// (or "1"). The refill single-flight marker is a separate TTL key now, so an
// old field can never block the next claim forever.
func TestClaimRadioFillingIgnoresLegacyHashField(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()
	session := "LEGACYSTREAM"

	if err := SetPlaybackField(ctx, rdb, session, "radio_filling", "0"); err != nil {
		t.Fatal(err)
	}
	ps, _ := GetPlayback(ctx, rdb, session)
	if ps == nil || ps.RadioFilling {
		t.Fatal("legacy '0' hash field must not be treated as filling")
	}
	if !ClaimRadioFilling(ctx, rdb, session) {
		t.Fatal("claim must succeed despite the legacy '0' field")
	}
	ps, _ = GetPlayback(ctx, rdb, session)
	if !ps.RadioFilling {
		t.Fatal("expected filling after claim")
	}
	if ClaimRadioFilling(ctx, rdb, session) {
		t.Fatal("second claim must fail while the first is in flight")
	}
	if err := ClearRadioFilling(ctx, rdb, session); err != nil {
		t.Fatal(err)
	}
	ps, _ = GetPlayback(ctx, rdb, session)
	if ps.RadioFilling {
		t.Fatal("expected not filling after clear")
	}
	if !ClaimRadioFilling(ctx, rdb, session) {
		t.Fatal("claim after clear must succeed")
	}
}
