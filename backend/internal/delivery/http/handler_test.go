package http

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/bebradio/backend-go/internal/config"
	"github.com/bebradio/backend-go/internal/delivery/ws"
	"github.com/bebradio/backend-go/internal/domain/entity"
	"github.com/bebradio/backend-go/internal/domain/repository"
	"github.com/bebradio/backend-go/internal/usecase"
	"github.com/redis/go-redis/v9"
)

var testLog = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))

type testDeps struct {
	userRepo   *repository.MockUserRepo
	roomRepo   *repository.MockRoomRepo
	streamRepo *repository.MockStreamRepo
	trackRepo  *repository.MockTrackRepo
	media      *repository.MockMediaClient
	auth       *usecase.AuthUsecase
	authUC     *usecase.AuthUsecase
	roomUC     *usecase.RoomUsecase
	streamUC   *usecase.StreamUsecase
	userUC     *usecase.UserUsecase
	searchUC   *usecase.SearchUsecase
	mediaUC    *usecase.MediaUsecase
	playback   *usecase.PlaybackUsecase
	server     *Server
}

func setupTestServer(t *testing.T) *testDeps {
	t.Helper()

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})

	userRepo := repository.NewMockUserRepo()
	roomRepo := repository.NewMockRoomRepo()
	streamRepo := repository.NewMockStreamRepo()
	mediaClient := repository.NewMockMediaClient()
	mediaClient.SearchFn = func(source, q string, l int) ([]map[string]any, error) {
		return []map[string]any{{"title": "Test Video", "media_id": "m1"}}, nil
	}
	mediaClient.ResolveFn = func(url string) (map[string]any, error) {
		return map[string]any{"id": "t1", "media_id": "m1", "title": "Test Video", "duration": float64(180)}, nil
	}
	mediaClient.EnsureFn = func(items []map[string]any) ([]string, error) {
		var ids []string
		for _, item := range items {
			if id, ok := item["media_id"].(string); ok {
				ids = append(ids, id)
			}
		}
		return ids, nil
	}
	mediaClient.MediaCaptionsFn = func(mediaID, lang string) (map[string]any, error) {
		return map[string]any{"lang": lang, "auto": false, "cues": []any{}}, nil
	}

	cfg := &config.Config{
		MaxDuration:        3600,
		CORSOrigins:        []string{"http://localhost:3000"},
		MashupUserQuota:    20,
		MashupMaxSize:      60 * 1024 * 1024,
		MashupCoverMaxSize: 5 * 1024 * 1024,
		RateLimitUpload:    5,
	}

	authBridge := repository.NewMockAuthBridge()
	authBridge.DecodeTokenFn = func(t string) (string, error) {
		return strings.TrimPrefix(t, "token_"), nil
	}
	authBridge.VerifyPasswordFn = func(p, h string) bool {
		return h == "hashed_"+p
	}
	auth := usecase.NewAuthUsecase(userRepo, authBridge, testLog)
	roomUC := usecase.NewRoomUsecase(roomRepo, userRepo, mediaClient, authBridge, testLog, rdb)
	streamUC := usecase.NewStreamUsecase(streamRepo, roomRepo, userRepo, testLog, rdb)
	userUC := usecase.NewUserUsecase(userRepo, testLog)
	searchUC := usecase.NewSearchUsecase(mediaClient, cfg, testLog)
	mediaUC := usecase.NewMediaUsecase(mediaClient, cfg, testLog, rdb)
	trackRepo := repository.NewMockTrackRepo()
	trackUC := usecase.NewTrackUsecase(trackRepo, mediaClient, cfg, testLog)
	playback := usecase.NewPlaybackUsecase(rdb)

	srv := NewServer(cfg, testLog, auth, roomUC, userUC, searchUC, mediaUC, playback, trackUC, ws.NewConnectionManager(testLog), rdb, streamUC)

	return &testDeps{
		userRepo:   userRepo,
		roomRepo:   roomRepo,
		streamRepo: streamRepo,
		trackRepo:  trackRepo,
		media:      mediaClient,
		auth:       auth,
		authUC:     auth,
		roomUC:     roomUC,
		streamUC:   streamUC,
		userUC:     userUC,
		searchUC:   searchUC,
		mediaUC:    mediaUC,
		playback:   playback,
		server:     srv,
	}
}

func registerUser(t *testing.T, d *testDeps, email, username, password string) string {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"email": email, "username": username, "password": password})
	req := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	token, _ := resp["token"].(string)
	return token
}

// === Auth Handler Tests ===

func TestHandleRegisterSuccess(t *testing.T) {
	d := setupTestServer(t)
	body, _ := json.Marshal(map[string]string{"email": "test@test.com", "username": "testuser", "password": "pass123"})
	req := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["token"] == nil || resp["token"] == "" {
		t.Error("expected non-empty token")
	}
	user := resp["user"].(map[string]any)
	if user["username"] != "testuser" {
		t.Errorf("expected username 'testuser', got '%v'", user["username"])
	}
}

func TestHandleRegisterInvalidEmail(t *testing.T) {
	d := setupTestServer(t)
	body, _ := json.Marshal(map[string]string{"email": "not-an-email", "username": "testuser", "password": "pass123"})
	req := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleRegisterShortUsername(t *testing.T) {
	d := setupTestServer(t)
	body, _ := json.Marshal(map[string]string{"email": "test@test.com", "username": "a", "password": "pass123"})
	req := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleRegisterLongUsername(t *testing.T) {
	d := setupTestServer(t)
	body, _ := json.Marshal(map[string]string{"email": "test@test.com", "username": "thisusernameiswaytoolongfortheregex", "password": "pass123"})
	req := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleRegisterDuplicateEmail(t *testing.T) {
	d := setupTestServer(t)
	body, _ := json.Marshal(map[string]string{"email": "dup@test.com", "username": "user1", "password": "pass123"})
	req := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	body2, _ := json.Marshal(map[string]string{"email": "dup@test.com", "username": "user2", "password": "pass123"})
	req2 := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(body2))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, req2)

	if w2.Code != 409 {
		t.Errorf("expected 409, got %d", w2.Code)
	}
}

func TestHandleLoginSuccess(t *testing.T) {
	d := setupTestServer(t)
	registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{"email": "test@test.com", "password": "pass123"})
	req := httptest.NewRequest("POST", "/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleLoginWrongPassword(t *testing.T) {
	d := setupTestServer(t)
	registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{"email": "test@test.com", "password": "wrong"})
	req := httptest.NewRequest("POST", "/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestHandleMeAuthenticated(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	req := httptest.NewRequest("GET", "/api/auth/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	user := resp["user"].(map[string]any)
	if user["username"] != "testuser" {
		t.Errorf("expected username 'testuser', got '%v'", user["username"])
	}
}

func TestHandleMeNotAuthenticated(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("GET", "/api/auth/me", nil)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestHandleMeInvalidToken(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("GET", "/api/auth/me", nil)
	req.Header.Set("Authorization", "Bearer invalid-token")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

// === Room Handler Tests ===

func TestHandleCreateRoom(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{"name": "Test Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["name"] != "Test Room" {
		t.Errorf("expected name 'Test Room', got '%v'", resp["name"])
	}
}

func TestHandleCreateRoomNoAuth(t *testing.T) {
	d := setupTestServer(t)

	body, _ := json.Marshal(map[string]string{"name": "Test Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestHandleCreateRoomDefaultName(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["name"] != "My Room" {
		t.Errorf("expected default name 'My Room', got '%v'", resp["name"])
	}
}

func TestHandleListRoomsEmpty(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("GET", "/api/rooms/", nil)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d", w.Code)
	}
	var resp []any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp) != 0 {
		t.Errorf("expected empty list, got %d items", len(resp))
	}
}

func TestHandleListRooms(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{"name": "Room1"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	req2 := httptest.NewRequest("GET", "/api/rooms/", nil)
	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, req2)

	var resp []any
	json.Unmarshal(w2.Body.Bytes(), &resp)
	if len(resp) != 1 {
		t.Errorf("expected 1 room, got %d", len(resp))
	}
}

func TestHandleGetRoom(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{"name": "Test Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	var createResp map[string]any
	json.Unmarshal(w.Body.Bytes(), &createResp)
	roomID := createResp["id"].(string)

	req2 := httptest.NewRequest("GET", "/api/rooms/"+roomID, nil)
	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, req2)

	if w2.Code != 200 {
		t.Errorf("expected 200, got %d", w2.Code)
	}
}

func TestHandleGetRoomNotFound(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("GET", "/api/rooms/nonexistent", nil)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 404 {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandleUpdateRoomOwner(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{"name": "Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	var createResp map[string]any
	json.Unmarshal(w.Body.Bytes(), &createResp)
	roomID := createResp["id"].(string)

	updateBody, _ := json.Marshal(map[string]bool{"is_private": true})
	req2 := httptest.NewRequest("PATCH", "/api/rooms/"+roomID, bytes.NewReader(updateBody))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, req2)

	if w2.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestHandleUpdateRoomNotOwner(t *testing.T) {
	d := setupTestServer(t)
	token1 := registerUser(t, d, "owner@test.com", "owner", "pass123")
	token2 := registerUser(t, d, "other@test.com", "other", "pass123")

	body, _ := json.Marshal(map[string]string{"name": "Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token1)
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	var createResp map[string]any
	json.Unmarshal(w.Body.Bytes(), &createResp)
	roomID := createResp["id"].(string)

	updateBody, _ := json.Marshal(map[string]bool{"is_private": true})
	req2 := httptest.NewRequest("PATCH", "/api/rooms/"+roomID, bytes.NewReader(updateBody))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("Authorization", "Bearer "+token2)
	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, req2)

	if w2.Code != 403 {
		t.Errorf("expected 403, got %d", w2.Code)
	}
}

func TestHandleDeleteRoom(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{"name": "Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	var createResp map[string]any
	json.Unmarshal(w.Body.Bytes(), &createResp)
	roomID := createResp["id"].(string)

	req2 := httptest.NewRequest("DELETE", "/api/rooms/"+roomID, nil)
	req2.Header.Set("Authorization", "Bearer "+token)
	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, req2)

	if w2.Code != 200 {
		t.Errorf("expected 200, got %d", w2.Code)
	}

	// Verify room is gone
	req3 := httptest.NewRequest("GET", "/api/rooms/"+roomID, nil)
	w3 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w3, req3)
	if w3.Code != 404 {
		t.Errorf("expected 404 after delete, got %d", w3.Code)
	}
}

func TestHandleDeleteRoomNotOwner(t *testing.T) {
	d := setupTestServer(t)
	token1 := registerUser(t, d, "owner@test.com", "owner", "pass123")
	token2 := registerUser(t, d, "other@test.com", "other", "pass123")

	body, _ := json.Marshal(map[string]string{"name": "Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token1)
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	var createResp map[string]any
	json.Unmarshal(w.Body.Bytes(), &createResp)
	roomID := createResp["id"].(string)

	req2 := httptest.NewRequest("DELETE", "/api/rooms/"+roomID, nil)
	req2.Header.Set("Authorization", "Bearer "+token2)
	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, req2)

	if w2.Code != 403 {
		t.Errorf("expected 403, got %d", w2.Code)
	}
}

func TestHandleJoinRoomNoPassword(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	body, _ := json.Marshal(map[string]string{"name": "Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	var createResp map[string]any
	json.Unmarshal(w.Body.Bytes(), &createResp)
	roomID := createResp["id"].(string)

	joinBody, _ := json.Marshal(map[string]string{"username": "joiner"})
	req2 := httptest.NewRequest("POST", "/api/rooms/"+roomID+"/join", bytes.NewReader(joinBody))
	req2.Header.Set("Content-Type", "application/json")
	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, req2)

	if w2.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
}

func TestHandleJoinRoomNotFound(t *testing.T) {
	d := setupTestServer(t)

	joinBody, _ := json.Marshal(map[string]string{"username": "joiner"})
	req := httptest.NewRequest("POST", "/api/rooms/nonexistent/join", bytes.NewReader(joinBody))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 404 {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

// === Search Handler Tests ===

func TestHandleSearchSuccess(t *testing.T) {
	d := setupTestServer(t)

	body, _ := json.Marshal(map[string]any{"query": "test song", "limit": 5})
	req := httptest.NewRequest("POST", "/api/search", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp []any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp) == 0 {
		t.Error("expected results")
	}
}

func TestHandleSearchEmptyQuery(t *testing.T) {
	d := setupTestServer(t)

	body, _ := json.Marshal(map[string]any{"query": ""})
	req := httptest.NewRequest("POST", "/api/search", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d", w.Code)
	}
	var resp []any
	json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp) != 0 {
		t.Errorf("expected empty results, got %d", len(resp))
	}
}

func TestHandleSearchInvalidBody(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("POST", "/api/search", bytes.NewReader([]byte("not json")))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 400 {
		t.Errorf("expected 400, got %d", w.Code)
	}
}

func TestHandleSearchForwardsSource(t *testing.T) {
	d := setupTestServer(t)
	var captured string
	d.media.SearchFn = func(source, q string, l int) ([]map[string]any, error) {
		captured = source
		return []map[string]any{{"title": "Hit", "source": source}}, nil
	}

	body, _ := json.Marshal(map[string]any{"query": "moderat", "source": "soundcloud"})
	req := httptest.NewRequest("POST", "/api/search", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if captured != "soundcloud" {
		t.Errorf("expected soundcloud source forwarded, got %q", captured)
	}
}

func TestHandleSearchRejectsUnknownSource(t *testing.T) {
	d := setupTestServer(t)
	body, _ := json.Marshal(map[string]any{"query": "query", "source": "spotify"})
	req := httptest.NewRequest("POST", "/api/search", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)

	if w.Code != 400 {
		t.Errorf("expected 400 for unknown source, got %d: %s", w.Code, w.Body.String())
	}
}

// === CORS Tests ===

func TestCORSMiddlewareAllowed(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("OPTIONS", "/api/rooms/", nil)
	req.Header.Set("Origin", "http://localhost:3000")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 204 {
		t.Errorf("expected 204 for OPTIONS, got %d", w.Code)
	}
	if w.Header().Get("Access-Control-Allow-Origin") != "http://localhost:3000" {
		t.Errorf("expected CORS origin header, got '%s'", w.Header().Get("Access-Control-Allow-Origin"))
	}
}

func TestCORSMiddlewareDisallowed(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("OPTIONS", "/api/rooms/", nil)
	req.Header.Set("Origin", "http://evil.com")
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Header().Get("Access-Control-Allow-Origin") != "" {
		t.Error("expected no CORS origin for disallowed origin")
	}
}

// === User Handler Tests ===

func TestHandleGetMe(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	req := httptest.NewRequest("GET", "/api/users/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestHandleGetMeNoAuth(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("GET", "/api/users/me", nil)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Errorf("expected 401, got %d", w.Code)
	}
}

func TestHandleGetUser(t *testing.T) {
	d := setupTestServer(t)
	userRepo := d.userRepo
	userRepo.Create(&entity.User{ID: "u1", Username: "publicuser", Email: "pub@test.com"})

	req := httptest.NewRequest("GET", "/api/users/u1", nil)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Errorf("expected 200, got %d", w.Code)
	}
	var resp map[string]any
	json.Unmarshal(w.Body.Bytes(), &resp)
	user := resp["user"].(map[string]any)
	if user["username"] != "publicuser" {
		t.Errorf("expected username 'publicuser', got '%v'", user["username"])
	}
	// Should not expose email in public profile
	if _, exists := user["email"]; exists {
		t.Error("public profile should not expose email")
	}
}

func TestHandleGetUserNotFound(t *testing.T) {
	d := setupTestServer(t)

	req := httptest.NewRequest("GET", "/api/users/nonexistent", nil)
	w := httptest.NewRecorder()

	d.server.Router.ServeHTTP(w, req)

	if w.Code != 404 {
		t.Errorf("expected 404, got %d", w.Code)
	}
}

func TestHandleGetLyricsUsesMediaID(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "lyr@test.com", "lyricuser", "pass123")

	var gotMediaID, gotLang string
	calls := 0
	d.media.MediaCaptionsFn = func(mediaID, lang string) (map[string]any, error) {
		calls++
		gotMediaID, gotLang = mediaID, lang
		return map[string]any{
			"lang": "en",
			"auto": false,
			"cues": []any{map[string]any{"start": 1.0, "dur": 2.0, "text": "hi"}},
		}, nil
	}

	body, _ := json.Marshal(map[string]string{"name": "Lyrics Room"})
	req := httptest.NewRequest("POST", "/api/rooms/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)
	var createResp map[string]any
	json.Unmarshal(w.Body.Bytes(), &createResp)
	roomID := createResp["id"].(string)

	// No current track: available=false, media client not called.
	rw := httptest.NewRecorder()
	d.server.Router.ServeHTTP(rw, httptest.NewRequest("GET", "/api/rooms/"+roomID+"/lyrics", nil))
	if rw.Code != 200 {
		t.Fatalf("no-track lyrics: expected 200, got %d: %s", rw.Code, rw.Body.String())
	}
	var empty map[string]any
	json.Unmarshal(rw.Body.Bytes(), &empty)
	if empty["available"] != false {
		t.Errorf("no-track lyrics: expected available=false, got %v", empty["available"])
	}
	if calls != 0 {
		t.Errorf("no-track lyrics: media client called %d times, expected 0", calls)
	}

	// Add a track (mock Resolve gives media_id "m1"), then lyrics resolve by MediaID.
	queueBody, _ := json.Marshal(map[string]string{"url": "https://youtu.be/x"})
	qr := httptest.NewRequest("POST", "/api/rooms/"+roomID+"/queue", bytes.NewReader(queueBody))
	qr.Header.Set("Content-Type", "application/json")
	qr.Header.Set("Authorization", "Bearer "+token)
	qw := httptest.NewRecorder()
	d.server.Router.ServeHTTP(qw, qr)
	if qw.Code != 200 {
		t.Fatalf("queue add: expected 200, got %d: %s", qw.Code, qw.Body.String())
	}

	w2 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w2, httptest.NewRequest("GET", "/api/rooms/"+roomID+"/lyrics?lang=en", nil))
	if w2.Code != 200 {
		t.Fatalf("lyrics: expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	var got map[string]any
	json.Unmarshal(w2.Body.Bytes(), &got)
	if got["available"] != true {
		t.Errorf("expected available=true, got %v", got["available"])
	}
	if gotMediaID != "m1" {
		t.Errorf("expected media client called with mediaID \"m1\", got %q", gotMediaID)
	}
	if gotLang != "en" {
		t.Errorf("expected lang \"en\", got %q", gotLang)
	}
	if _, ok := got["cues"].([]any); !ok {
		t.Errorf("expected cues array, got %T", got["cues"])
	}
}

// === Refresh / Logout ===

func loginRefreshCookie(t *testing.T, d *testDeps) string {
	t.Helper()
	registerUser(t, d, "test@test.com", "testuser", "pass123")
	body, _ := json.Marshal(map[string]string{"email": "test@test.com", "password": "pass123"})
	req := httptest.NewRequest("POST", "/api/auth/login", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("login: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "bebradio_refresh" && c.Value != "" {
			return c.Value
		}
	}
	t.Fatal("refresh cookie not set on login")
	return ""
}

func postRefresh(t *testing.T, d *testDeps, cookieVal string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/auth/refresh", nil)
	if cookieVal != "" {
		req.AddCookie(&http.Cookie{Name: "bebradio_refresh", Value: cookieVal})
	}
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)
	return w
}

func TestLoginSetsRefreshCookie(t *testing.T) {
	d := setupTestServer(t)
	body, _ := json.Marshal(map[string]string{"email": "a@a.com", "username": "alice", "password": "pass123"})
	rr := httptest.NewRequest("POST", "/api/auth/register", bytes.NewReader(body))
	rr.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, rr)
	if w.Code != 200 {
		t.Fatalf("register: expected 200, got %d", w.Code)
	}

	var cookie *http.Cookie
	for _, c := range w.Result().Cookies() {
		if c.Name == "bebradio_refresh" {
			cookie = c
		}
	}
	if cookie == nil || cookie.Value == "" {
		t.Fatal("expected non-empty bebradio_refresh cookie")
	}
	if !cookie.HttpOnly {
		t.Error("cookie must be HttpOnly")
	}
	if cookie.Path != "/api/auth" {
		t.Errorf("cookie path must be /api/auth, got %q", cookie.Path)
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie SameSite must be Lax, got %v", cookie.SameSite)
	}
	if cookie.MaxAge <= 0 {
		t.Errorf("cookie MaxAge must be > 0, got %d", cookie.MaxAge)
	}
}

func TestRefreshRotatesSession(t *testing.T) {
	d := setupTestServer(t)
	c1 := loginRefreshCookie(t, d)

	w1 := postRefresh(t, d, c1)
	if w1.Code != 200 {
		t.Fatalf("refresh #1: expected 200, got %d: %s", w1.Code, w1.Body.String())
	}
	var resp1 map[string]any
	json.Unmarshal(w1.Body.Bytes(), &resp1)
	access, _ := resp1["token"].(string)
	if access == "" {
		t.Fatal("expected new access token")
	}

	var c2 string
	for _, c := range w1.Result().Cookies() {
		if c.Name == "bebradio_refresh" {
			if !c.HttpOnly {
				t.Error("rotated cookie must be HttpOnly")
			}
			c2 = c.Value
		}
	}
	if c2 == "" {
		t.Fatal("expected rotated refresh cookie")
	}
	if c2 == c1 {
		t.Error("refresh must be rotated (new value)")
	}

	// СЂРѕС‚РёСЂРѕРІР°РЅРЅС‹Р№ СЂР°Р±РѕС‚Р°РµС‚
	if w2 := postRefresh(t, d, c2); w2.Code != 200 {
		t.Errorf("refresh #2 (rotated): expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	// СЃС‚Р°СЂС‹Р№ Р¶РёРІС‘С‚ grace-РїРµСЂРёРѕРґ: РїР°СЂР°Р»Р»РµР»СЊРЅР°СЏ РІРєР»Р°РґРєР° СЃ С‚РµРј Р¶Рµ access
	// РёРґС‘С‚ РІ /refresh РѕРґРЅРѕРІСЂРµРјРµРЅРЅРѕ Рё РЅРµ РґРѕР»Р¶РЅР° РїРѕР»СѓС‡РёС‚СЊ 401 в†’ СЂР°Р·Р»РѕРіРёРЅ
	if w3 := postRefresh(t, d, c1); w3.Code != 200 {
		t.Errorf("refresh #3 (old, grace): expected 200, got %d: %s", w3.Code, w3.Body.String())
	}
}

func TestRefreshConcurrentTabs(t *testing.T) {
	d := setupTestServer(t)
	c1 := loginRefreshCookie(t, d)

	// РґРІРµ РІРєР»Р°РґРєРё СЃ РїСЂРѕС‚СѓС…С€РёРј access РѕР±РЅРѕРІР»СЏСЋС‚СЃСЏ РѕРґРЅРѕРІСЂРµРјРµРЅРЅРѕ РѕРґРЅРёРј jti
	w1 := postRefresh(t, d, c1)
	w2 := postRefresh(t, d, c1)
	if w1.Code != 200 {
		t.Fatalf("tab1 refresh: expected 200, got %d: %s", w1.Code, w1.Body.String())
	}
	if w2.Code != 200 {
		t.Fatalf("tab2 refresh: expected 200, got %d: %s", w2.Code, w2.Body.String())
	}
	// РѕР±Рµ РЅРѕРІС‹Рµ С†РµРїРѕС‡РєРё Р¶РёРІС‹ вЂ” С‡СЊСЏ Р±С‹ РєСѓРєР° РЅРё РїРѕР±РµРґРёР»Р° РІ Р±СЂР°СѓР·РµСЂРµ
	for i, w := range []*httptest.ResponseRecorder{w1, w2} {
		var c string
		for _, ck := range w.Result().Cookies() {
			if ck.Name == "bebradio_refresh" {
				c = ck.Value
			}
		}
		if c == "" {
			t.Fatalf("tab%d: expected rotated cookie", i+1)
		}
		if w := postRefresh(t, d, c); w.Code != 200 {
			t.Errorf("tab%d chain: expected 200, got %d", i+1, w.Code)
		}
	}
}

func TestRefreshWithoutCookie(t *testing.T) {
	d := setupTestServer(t)
	if w := postRefresh(t, d, ""); w.Code != 401 {
		t.Errorf("expected 401 without cookie, got %d", w.Code)
	}
}

func TestRefreshRejectsAccessTokenAsCookie(t *testing.T) {
	d := setupTestServer(t)
	token := registerUser(t, d, "test@test.com", "testuser", "pass123")

	w := postRefresh(t, d, token) // access-С‚РѕРєРµРЅ РІРјРµСЃС‚Рѕ refresh
	if w.Code != 401 {
		t.Errorf("access token as cookie must be 401, got %d", w.Code)
	}
}

func TestRefreshUnknownJTI(t *testing.T) {
	d := setupTestServer(t)
	if w := postRefresh(t, d, "refresh_someone#9999"); w.Code != 401 {
		t.Errorf("unknown jti must be 401, got %d", w.Code)
	}
}

func TestLogoutRevokesRefresh(t *testing.T) {
	d := setupTestServer(t)
	c1 := loginRefreshCookie(t, d)

	req := httptest.NewRequest("POST", "/api/auth/logout", nil)
	req.AddCookie(&http.Cookie{Name: "bebradio_refresh", Value: c1})
	w := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("logout: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	// РєСѓРєР° РѕС‡РёС‰РµРЅР°
	cleared := false
	for _, c := range w.Result().Cookies() {
		if c.Name == "bebradio_refresh" && (c.Value == "" || c.MaxAge < 0) {
			cleared = true
		}
	}
	if !cleared {
		t.Error("logout must clear refresh cookie")
	}
	// РѕС‚РѕР·РІР°РЅ вЂ” РїСЂРµР¶РЅРёР№ refresh РјС‘СЂС‚РІ
	if w2 := postRefresh(t, d, c1); w2.Code != 401 {
		t.Errorf("refresh after logout must be 401, got %d", w2.Code)
	}
	// РёРґРµРјРїРѕС‚РµРЅС‚РµРЅ Р±РµР· РєСѓРєРё
	req2 := httptest.NewRequest("POST", "/api/auth/logout", nil)
	w3 := httptest.NewRecorder()
	d.server.Router.ServeHTTP(w3, req2)
	if w3.Code != 200 {
		t.Errorf("logout without cookie: expected 200, got %d", w3.Code)
	}
}
