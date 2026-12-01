package main

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func testApp(t *testing.T) (*App, *Store) {
	t.Helper()
	st, err := openStore(t.TempDir() + "/game.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	cfg := Settings{Host: "127.0.0.1", Port: "0", DatabasePath: "", MaxContextTokens: 200000}
	hub := newHub()
	g := newGame(st, newAIClient(cfg), hub, cfg)
	return newApp(st, g, cfg), st
}

func TestServerIssuedRecoveryKeyAndSessionInit(t *testing.T) {
	app, st := testApp(t)
	ts := httptest.NewServer(app)
	defer ts.Close()
	resp, err := http.Post(ts.URL+"/api/register", "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("register status=%d", resp.StatusCode)
	}
	var account map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&account); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	// Registration cannot silently mint another identity while the first one is active.
	conflictReq, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/register", nil)
	conflictReq.AddCookie(resp.Cookies()[0])
	conflictResp, err := http.DefaultClient.Do(conflictReq)
	if err != nil {
		t.Fatal(err)
	}
	conflictResp.Body.Close()
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("register while logged in status=%d", conflictResp.StatusCode)
	}
	token := account["recovery_key"]
	userID := account["username"]
	if len(token) != 43 {
		t.Fatalf("expected 256-bit base64url recovery key, length=%d", len(token))
	}
	if len(userID) != 32 {
		t.Fatalf("unexpected opaque user id: %q", userID)
	}
	cookie := resp.Cookies()[0]
	if !cookie.HttpOnly || cookie.SameSite != http.SameSiteLaxMode {
		t.Fatalf("unsafe session cookie: %+v", cookie)
	}
	if id, err := st.Authenticate(token); err != nil || id != userID {
		t.Fatalf("authenticate returned %q, %v", id, err)
	}
	if _, err := st.Authenticate(".."); err == nil {
		t.Fatal("short/path-like credentials must not authenticate")
	}
	var stored string
	if err := st.db.QueryRow(`SELECT token_hash FROM users WHERE id=?`, userID).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == token {
		t.Fatal("plaintext recovery token must not be stored")
	}

	req, _ := http.NewRequest(http.MethodPost, ts.URL+"/api/game/init", nil)
	req.AddCookie(cookie)
	initResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer initResp.Body.Close()
	if initResp.StatusCode != http.StatusOK {
		t.Fatalf("init status=%d", initResp.StatusCode)
	}
	var public Session
	if err := json.NewDecoder(initResp.Body).Decode(&public); err != nil {
		t.Fatal(err)
	}
	if _, ok := public["internal_history"]; ok {
		t.Fatal("private model context leaked through game init")
	}
	if public["player_id"] != userID {
		t.Fatalf("player_id=%v, want %s", public["player_id"], userID)
	}
	if intValue(public["opportunities_remaining"], -1) != 10 {
		t.Fatalf("unexpected initial opportunities: %v", public["opportunities_remaining"])
	}

	loginBody, _ := json.Marshal(map[string]string{"key": token})
	loginResp, err := http.Post(ts.URL+"/api/login", "application/json", bytes.NewReader(loginBody))
	if err != nil {
		t.Fatal(err)
	}
	defer loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login status=%d", loginResp.StatusCode)
	}
	badResp, err := http.Post(ts.URL+"/api/login", "application/json", strings.NewReader(`{"key":"../sessions"}`))
	if err != nil {
		t.Fatal(err)
	}
	defer badResp.Body.Close()
	if badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("arbitrary identity was accepted: status=%d", badResp.StatusCode)
	}
}

func TestInitResumesPersistedProgressWithoutDailyReset(t *testing.T) {
	app, st := testApp(t)
	id, token, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	session, err := app.game.Init(id)
	if err != nil {
		t.Fatal(err)
	}
	session["opportunities_remaining"] = 3
	session["story_summary"] = "persisted test progress"
	if err := app.game.save(id, session); err != nil {
		t.Fatal(err)
	}
	resumed, err := app.game.Init(id)
	if err != nil {
		t.Fatal(err)
	}
	if intValue(resumed["opportunities_remaining"], -1) != 3 || resumed["story_summary"] != "persisted test progress" {
		t.Fatalf("existing session was reset: %#v", resumed)
	}
	if _, err := st.Authenticate(token); err != nil {
		t.Fatal(err)
	}
}

func TestWebSocketUsesGzipAndSupportsMultipleConnections(t *testing.T) {
	app, st := testApp(t)
	ts := httptest.NewServer(app)
	defer ts.Close()
	id, token, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	url := "ws" + strings.TrimPrefix(ts.URL, "http") + "/api/ws"
	connect := func() *websocket.Conn {
		d := websocket.Dialer{}
		hdr := http.Header{}
		hdr.Add("Cookie", "player_key="+token)
		hdr.Add("Origin", ts.URL)
		c, _, e := d.Dial(url, hdr)
		if e != nil {
			t.Fatal(e)
		}
		return c
	}
	c1 := connect()
	defer c1.Close()
	c2 := connect()
	defer c2.Close()
	for _, c := range []*websocket.Conn{c1, c2} {
		_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
		_, data, e := c.ReadMessage()
		if e != nil {
			t.Fatal(e)
		}
		zr, e := gzip.NewReader(bytes.NewReader(data))
		if e != nil {
			t.Fatal(e)
		}
		raw, e := io.ReadAll(zr)
		_ = zr.Close()
		if e != nil {
			t.Fatal(e)
		}
		var message map[string]any
		if e := json.Unmarshal(raw, &message); e != nil {
			t.Fatal(e)
		}
		if message["type"] != "full_state" {
			t.Fatalf("message type=%v", message["type"])
		}
	}
}

func TestModifierGodBackdoorAndStateUpdateGuard(t *testing.T) {
	app, st := testApp(t)
	token, err := st.ProvisionGod()
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	if err := app.game.BeginAction(id, modifierCommand, nil); err != nil {
		t.Fatal(err)
	}
	s, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if !boolValue(s["modifier_mode"]) {
		t.Fatal("/修改器 god backdoor was not retained")
	}
	if err := app.game.BeginAction(id, "__modifier_update__", map[string]any{"opportunities_remaining": 99, "current_life": map[string]any{"灵石": 25}}); err != nil {
		t.Fatal(err)
	}
	s, err = st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if intValue(s["opportunities_remaining"], -1) != 99 || intValue(mapValue(s["current_life"])["灵石"], -1) != 25 {
		t.Fatalf("modifier did not apply: %#v", s)
	}
	if err := app.game.BeginAction(id, modifierCommand, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.game.BeginAction(id, "__modifier_update__", map[string]any{"opportunities_remaining": 777}); err == nil {
		t.Fatal("modifier panel update accepted after disabling backdoor")
	}
}

func TestStateUpdateAndAIJSONParsing(t *testing.T) {
	s := Session{"current_life": map[string]any{"物品": []any{"药草"}}, "internal_history": []any{}, "unchecked_rounds_count": 7}
	applyUpdate(s, map[string]any{"current_life.灵石": json.Number("12"), "current_life.物品+": []any{"玉佩"}, "unchecked_rounds_count": -99, "internal_history": []any{"injected"}})
	life := mapValue(s["current_life"])
	if intValue(life["灵石"], -1) != 12 || len(stringSlice(life["物品"])) != 2 {
		t.Fatalf("nested/delta update failed: %#v", life)
	}
	if intValue(s["unchecked_rounds_count"], -1) != 7 {
		t.Fatal("model could overwrite server-owned anti-cheat counter")
	}
	if len(stringSlice(s["internal_history"])) != 0 {
		t.Fatal("model overwrote internal prompt history")
	}
	parsed, err := parseAIResult("Here is JSON: {\"narrative\":\"a } brace\",\"state_update\":{\"current_life.灵石\":2}} trailing")
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Narrative != "a } brace" || intValue(parsed.StateUpdate["current_life.灵石"], -1) != 2 {
		t.Fatalf("parsed=%+v", parsed)
	}
}

func TestMissingSessionReturnsNoRows(t *testing.T) {
	app, st := testApp(t)
	_, err := st.GetSession("nonexistent")
	if err != sql.ErrNoRows {
		t.Fatalf("err=%v", err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/game/init", nil)
	app.ServeHTTP(w, r)
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("unauth init status=%d", w.Code)
	}
}

func TestGameActionRollAndSettlementAgainstMockAI(t *testing.T) {
	var mu sync.Mutex
	primaryCalls := 0
	aiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model    string        `json:"model"`
			Messages []ChatMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode AI request: %v", err)
			http.Error(w, "bad request", 400)
			return
		}
		content := ""
		if request.Model == "mock-cheat" {
			content = "<verdict><level>正常</level><reason>玩家行为符合规范</reason></verdict>"
		} else {
			mu.Lock()
			switch primaryCalls {
			case 0:
				content = `{"narrative":"新梦开启","state_update":{"is_in_trial":true,"opportunities_remaining":9,"current_life":{"灵石":1}}}`
			case 1:
				content = `{"narrative":"你欲试探天命","roll_request":{"type":"悟性判定","target":100,"sides":100}}`
			case 2:
				content = `{"narrative":"判定之后，你发现一枚灵石。","state_update":{"current_life.灵石":2}}`
			case 3:
				content = `{"narrative":"你选择破碎虚空。","state_update":{"is_in_trial":false,"trigger_program":{"name":"spiritStoneConverter","spirit_stones":2}}}`
			default:
				content = `{"narrative":"unexpected extra request","state_update":{}}`
			}
			primaryCalls++
			mu.Unlock()
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"content": content}}}})
	}))
	defer aiServer.Close()

	st, err := openStore(t.TempDir() + "/game.db")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	cfg := Settings{Host: "127.0.0.1", Port: "0", OpenAIKey: "mock-secret", OpenAIBaseURL: aiServer.URL, OpenAIModel: "mock-game", CheatModel: "mock-cheat", MaxContextTokens: 200000}
	hub := newHub()
	game := newGame(st, newAIClient(cfg), hub, cfg)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := game.Init(id); err != nil {
		t.Fatal(err)
	}
	act := func(action string) {
		t.Helper()
		if err := game.BeginAction(id, action, nil); err != nil {
			t.Fatalf("begin %q: %v", action, err)
		}
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			s, e := st.GetSession(id)
			if e == nil && !boolValue(s["is_processing"]) {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		s, _ := st.GetSession(id)
		t.Fatalf("game action %q did not finish: %#v", action, s)
	}
	act("开始试炼")
	if s, _ := st.GetSession(id); intValue(s["opportunities_remaining"], -1) != 9 {
		t.Fatal("new trial did not consume one opportunity")
	}
	act("我尝试翻越山脊")
	act("破碎虚空")
	s, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if !boolValue(s["daily_success_achieved"]) {
		t.Fatal("successful escape did not end the day's trials")
	}
	if boolValue(s["is_processing"]) {
		t.Fatal("processing lock was not cleared")
	}
	if strings.Contains(strings.Join(asStrings(s["display_history"]), "\n"), "功德圆满") == false {
		t.Fatal("settlement narrative was not saved")
	}
	mu.Lock()
	calls := primaryCalls
	mu.Unlock()
	if calls != 4 {
		t.Fatalf("primary AI calls=%d, want 4", calls)
	}
}
func asStrings(v any) []string {
	var out []string
	for _, x := range stringSlice(v) {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func TestLegacyMigrationKeepsPathLikeCredentialsInsideSQLite(t *testing.T) {
	root := t.TempDir()
	oldWorkingDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(root); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldWorkingDir) })
	sentinel := filepath.Join(root, "victim.txt")
	if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	legacyDir := filepath.Join(root, "game_data", "sessions", "old-session")
	if err := os.MkdirAll(legacyDir, 0700); err != nil {
		t.Fatal(err)
	}
	meta := `{"player_id":"../victim.txt","opportunities_remaining":4,"is_in_trial":true}`
	if err := os.WriteFile(filepath.Join(legacyDir, "meta.json"), []byte(meta), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "internal_history.jsonl"), []byte(`{"role":"system","content":"kept"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyDir, "display_history.jsonl"), []byte(`"old story"`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	st, err := openStore(filepath.Join(root, "game_data", "game.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	id, err := st.Authenticate("../victim.txt")
	if err != nil {
		t.Fatalf("legacy credential failed to authenticate: %v", err)
	}
	session, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if session["player_id"] != id || intValue(session["opportunities_remaining"], -1) != 4 {
		t.Fatalf("legacy state not imported correctly: %#v", session)
	}
	if _, err := st.Authenticate("../../victim.txt"); err == nil {
		t.Fatal("unknown path-like key unexpectedly authenticated")
	}
	b, err := os.ReadFile(sentinel)
	if err != nil || string(b) != "keep" {
		t.Fatalf("path-like legacy key affected filesystem: %q, %v", b, err)
	}
}

func TestFrontendIsEmbedded(t *testing.T) {
	app, _ := testApp(t)
	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET / status=%d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "浮生十梦") {
		t.Fatal("embedded frontend index missing expected page title")
	}
}
