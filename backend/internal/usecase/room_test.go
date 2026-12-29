package usecase

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/bebradio/backend-go/internal/config"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/domain/repository"
	"github.com/bebradio/backend-go/internal/infrastructure/redisc"
	"github.com/redis/go-redis/v9"
)

var testLog2 = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

func testConfig() *config.Config {
	return &config.Config{
		RadioRefillAt:    1,
		RadioBatch:       3,
		MaxDuration:      3600,
		AutoAdvanceGrace: 2.5,
	}
}

func TestCreateRoom(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, access, err := uc.CreateRoom(ctx, "Test Room", "owner1", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rm.Name != "Test Room" {
		t.Errorf("expected name 'Test Room', got '%s'", rm.Name)
	}
	if rm.OwnerID != "owner1" {
		t.Errorf("expected owner_id 'owner1', got '%s'", rm.OwnerID)
	}
	if len(rm.ID) != 6 {
		t.Errorf("expected 6-char ID, got '%s'", rm.ID)
	}
	if access == "" {
		t.Error("expected non-empty access token")
	}
	if rm.PasswordHash != nil {
		t.Error("expected nil password hash when no password set")
	}
}

func TestCreateRoomWithPassword(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, _, err := uc.CreateRoom(ctx, "Private Room", "owner1", "secret123")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if rm.PasswordHash == nil {
		t.Error("expected non-nil password hash")
	}
}

func TestGetOrLoadRoom(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, _, _ := uc.CreateRoom(ctx, "Test Room", "owner1", "")

	found, err := uc.GetOrLoadRoom(ctx, rm.ID)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found == nil {
		t.Fatal("expected to find room")
	}
	if found.ID != rm.ID {
		t.Errorf("expected room ID '%s', got '%s'", rm.ID, found.ID)
	}
}

func TestGetOrLoadRoomFromDB(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	room := entity.NewRoom("DB001", "DB Room", "owner1")
	roomRepo.Save(room)

	found, err := uc.GetOrLoadRoom(ctx, "DB001")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if found.Name != "DB Room" {
		t.Errorf("expected name 'DB Room', got '%s'", found.Name)
	}
}

func TestGetOrLoadRoomNotFound(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	_, err := uc.GetOrLoadRoom(ctx, "NONEXISTENT")
	if err == nil {
		t.Fatal("expected error for nonexistent room")
	}
}

func TestHasRoomAccessNoPassword(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm := entity.NewRoom("X", "R", "O")
	if !uc.HasRoomAccess(rm, "", "") {
		t.Error("expected access for room without password")
	}
}

func TestHasRoomAccessOwner(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	hash := "hashed_password"
	rm := entity.NewRoom("X", "R", "owner1")
	rm.PasswordHash = &hash

	if !uc.HasRoomAccess(rm, "owner1", "") {
		t.Error("expected owner to have access")
	}
}

func TestHasRoomAccessWithToken(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	hash := "hashed_password"
	rm := entity.NewRoom("X", "R", "owner1")
	rm.PasswordHash = &hash

	if !uc.HasRoomAccess(rm, "other_user", "room_token_X") {
		t.Error("expected access with valid room token")
	}
}

func TestHasRoomAccessDenied(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	hash := "hashed_password"
	rm := entity.NewRoom("X", "R", "owner1")
	rm.PasswordHash = &hash

	if uc.HasRoomAccess(rm, "other_user", "") {
		t.Error("expected denied without token")
	}
}

func TestJoinRoomNoPassword(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm := entity.NewRoom("X", "R", "O")

	token, err := uc.JoinRoom(rm, "", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if token == "" {
		t.Error("expected non-empty token")
	}
}

func TestJoinRoomCorrectPassword(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	hash := "hashed_secret123"
	rm := entity.NewRoom("X", "R", "O")
	rm.PasswordHash = &hash

	token, err := uc.JoinRoom(rm, "secret123", "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if token == "" {
		t.Error("expected non-empty token")
	}
}

func TestJoinRoomWrongPassword(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	hash := "hashed_secret123"
	rm := entity.NewRoom("X", "R", "O")
	rm.PasswordHash = &hash

	_, err := uc.JoinRoom(rm, "wrongpassword", "")
	if err == nil {
		t.Fatal("expected error for wrong password")
	}
	be, ok := err.(*BusinessError)
	if !ok {
		t.Fatalf("expected BusinessError, got %T", err)
	}
	if be.Code != 403 {
		t.Errorf("expected 403, got %d", be.Code)
	}
}

func TestUpdateRoomSettings(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm := entity.NewRoom("X", "R", "O")

	f := false
	tr := true
	if err := uc.UpdateRoomSettings(ctx, rm, &tr, &f, nil, nil); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !rm.AllowAnonymousAdd {
		t.Error("expected AllowAnonymousAdd true")
	}
	if rm.IsPrivate {
		t.Error("expected IsPrivate false")
	}
}

func TestUpdateRoomSettingsSetPassword(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm := entity.NewRoom("X", "R", "O")

	pw := "newpassword"
	if err := uc.UpdateRoomSettings(ctx, rm, nil, nil, nil, &pw); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if rm.PasswordHash == nil {
		t.Error("expected password hash to be set")
	}
}

func TestUpdateRoomSettingsRemovePassword(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	hash := "old_hash"
	rm := entity.NewRoom("X", "R", "O")
	rm.PasswordHash = &hash

	pw := ""
	if err := uc.UpdateRoomSettings(ctx, rm, nil, nil, nil, &pw); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if rm.PasswordHash != nil {
		t.Error("expected password hash to be removed")
	}
}

func TestDeleteRoom(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, _, _ := uc.CreateRoom(ctx, "To Delete", "owner1", "")

	err := uc.DeleteRoom(ctx, rm)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	found, _ := uc.GetOrLoadRoom(ctx, rm.ID)
	if found != nil {
		t.Error("expected room to be removed")
	}
}

func TestListPublicRooms(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	uc.CreateRoom(ctx, "Public Room", "owner1", "")

	rooms, err := uc.ListPublicRooms(ctx, 50, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rooms) != 1 {
		t.Errorf("expected 1 public room, got %d", len(rooms))
	}
}

func TestListPublicRoomsExposesAutoRadio(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, _, _ := uc.CreateRoom(ctx, "Station", "owner1", "")
	rm.AutoRadio = true
	roomRepo.Save(rm)
	uc.CreateRoom(ctx, "Plain", "owner1", "")

	rooms, err := uc.ListPublicRooms(ctx, 50, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rooms) != 2 {
		t.Fatalf("expected 2 public rooms, got %d", len(rooms))
	}
	byName := map[string]map[string]any{}
	for _, r := range rooms {
		name, _ := r["name"].(string)
		byName[name] = r
	}
	if auto, _ := byName["Station"]["auto_radio"].(bool); !auto {
		t.Error("expected auto_radio=true for the station room")
	}
	if auto, _ := byName["Plain"]["auto_radio"].(bool); auto {
		t.Error("expected auto_radio=false for the plain room")
	}
}

func TestListPublicRoomsExcludesPrivate(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, _, _ := uc.CreateRoom(ctx, "Private Room", "owner1", "")
	rm.IsPrivate = true
	roomRepo.Save(rm)

	rooms, _ := uc.ListPublicRooms(ctx, 50, 0)
	if len(rooms) != 0 {
		t.Errorf("expected 0 public rooms, got %d", len(rooms))
	}
}

func TestListRoomsIncludesPrivateWhenRequested(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, _, _ := uc.CreateRoom(ctx, "Private Room", "owner1", "")
	rm.IsPrivate = true
	roomRepo.Save(rm)

	rooms, err := uc.ListRooms(ctx, 50, 0, true)
	if err != nil {
		t.Fatalf("ListRooms failed: %v", err)
	}
	if len(rooms) != 1 {
		t.Fatalf("expected 1 room, got %d", len(rooms))
	}
}

func TestListPublicRoomsLimitOffsetAndCounts(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	busy, _, _ := uc.CreateRoom(ctx, "Busy", "owner1", "")
	quiet, _, _ := uc.CreateRoom(ctx, "Quiet", "owner1", "")
	_, _, _ = uc.CreateRoom(ctx, "Locked", "owner1", "secret")

	// РћРЅР»Р°Р№РЅ/РѕС‡РµСЂРµРґСЊ/РёРіСЂР° РѕРґРЅРёРј РїР°Р№РїР»Р°Р№РЅРѕРј, Р° РЅРµ РїРѕС€С‚СѓС‡РЅРѕ.
	rdb.HSet(ctx, redisc.RoomKey(busy.ID, "presence"), "c1", "{}", "c2", "{}")
	rdb.RPush(ctx, redisc.RoomKey(busy.ID, "queue"), "{}", "{}")
	rdb.HSet(ctx, redisc.RoomKey(busy.ID, "state"), "is_playing", "1")
	rdb.HSet(ctx, redisc.RoomKey(quiet.ID, "presence"), "c1", "{}")

	rooms, err := uc.ListPublicRooms(ctx, 2, 0)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(rooms) != 2 {
		t.Fatalf("expected 2 rooms on first chunk, got %d", len(rooms))
	}
	// РЎРѕСЂС‚РёСЂРѕРІРєР° РїРѕ РѕРЅР»Р°Р№РЅСѓ: Busy (2) РїРµСЂРІР°СЏ.
	if rooms[0]["name"] != "Busy" {
		t.Errorf("expected Busy first, got %v", rooms[0]["name"])
	}
	if rooms[0]["user_count"] != 2 {
		t.Errorf("expected user_count=2, got %v", rooms[0]["user_count"])
	}
	if rooms[0]["track_count"] != 2 {
		t.Errorf("expected track_count=2, got %v", rooms[0]["track_count"])
	}
	if rooms[0]["is_playing"] != true {
		t.Errorf("expected is_playing=true, got %v", rooms[0]["is_playing"])
	}

	// Р’С‚РѕСЂРѕР№ С‡Р°РЅРє.
	tail, err := uc.ListPublicRooms(ctx, 10, 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tail) != 1 {
		t.Fatalf("expected 1 room on second chunk, got %d", len(tail))
	}

	// has_password вЂ” РёР· SQL/РјРѕРєР°, Р±РµР· РѕС‚РґРµР»СЊРЅРѕРіРѕ FindByID.
	all, _ := uc.ListPublicRooms(ctx, 10, 0)
	byName := map[string]map[string]any{}
	for _, r := range all {
		name, _ := r["name"].(string)
		byName[name] = r
	}
	if byName["Locked"]["has_password"] != true {
		t.Errorf("expected has_password=true for Locked, got %v", byName["Locked"]["has_password"])
	}
	if byName["Busy"]["has_password"] != false {
		t.Errorf("expected has_password=false for Busy, got %v", byName["Busy"]["has_password"])
	}
}

func TestGetOrLoadRoomDoesNotResurrectSkippedTracks(t *testing.T) {
	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	ctx := context.Background()

	roomRepo := repository.NewMockRoomRepo()
	userRepo := repository.NewMockUserRepo()
	mediaClient := repository.NewMockMediaClient()
	auth := repository.NewMockAuthBridge()
	uc := NewRoomUsecase(roomRepo, userRepo, mediaClient, auth, testLog2, rdb)

	rm, _, _ := uc.CreateRoom(ctx, "Skip Room", "owner1", "")

	// Stale Postgres rows, as left behind by a skip that wasn't persisted yet.
	roomRepo.Tracks[rm.ID] = []*entity.Track{{ID: "stale1"}, {ID: "stale2"}}

	// First load hydrates Redis from Postgres.
	if _, err := uc.GetOrLoadRoom(ctx, rm.ID); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	q, _ := redisc.GetQueue(ctx, rdb, rm.ID)
	if len(q) != 2 {
		t.Fatalf("expected 2 hydrated tracks, got %d", len(q))
	}

	// Simulate skipping everything in Redis; Postgres stays stale.
	redisc.RemoveAt(ctx, rdb, rm.ID, 0)
	redisc.RemoveAt(ctx, rdb, rm.ID, 0)
	q, _ = redisc.GetQueue(ctx, rdb, rm.ID)
	if len(q) != 0 {
		t.Fatalf("expected empty queue after skips, got %d", len(q))
	}

	// Repeated loads (autoadvance ticks, new connections) must not resurrect.
	for i := 0; i < 3; i++ {
		if _, err := uc.GetOrLoadRoom(ctx, rm.ID); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	}
	q, _ = redisc.GetQueue(ctx, rdb, rm.ID)
	if len(q) != 0 {
		t.Errorf("skipped tracks resurrected: expected empty queue, got %d tracks", len(q))
	}
}
