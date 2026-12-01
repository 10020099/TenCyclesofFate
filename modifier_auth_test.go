package main

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestOrdinaryUserDeniedEvenWithForgedModifierState(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	// Simulate stale state from the previous unsafe release, not an authorized god.
	_, err = st.db.Exec(`UPDATE sessions SET state_json=json_set(state_json,'$.username','god','$.modifier_allowed',json('true'),'$.modifier_mode',json('true'),'$.current_life',json('{"姓名":"god"}')) WHERE user_id=?`, id)
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{modifierCommand, " /修改器 ", "__modifier_update__"} {
		if err := app.game.BeginAction(id, command, map[string]any{"opportunities_remaining": 999, "username": "god"}); err == nil || !strings.Contains(err.Error(), "仅用户名为 god") {
			t.Fatalf("ordinary user request %q was not rejected: %v", command, err)
		}
	}
	s, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if boolValue(s["modifier_mode"]) || boolValue(s["modifier_allowed"]) || s["username"] == "god" {
		t.Fatal("untrusted saved state granted modifier permissions")
	}
	if intValue(s["opportunities_remaining"], 0) != 10 {
		t.Fatal("rejected update changed state")
	}
}

func TestModelCannotEnableGodOrModifier(t *testing.T) {
	s := Session{"username": "ordinary", "modifier_allowed": false, "modifier_mode": false, "internal_history": []any{}, "unchecked_rounds_count": 2}
	applyUpdate(s, map[string]any{
		"username": "god", "modifier_allowed": true, "modifier_mode": true,
		"modifier_mode.value": true, "modifier_allowed+": true,
		"internal_history+": []any{"bad"}, "unchecked_rounds_count.x": -9,
		"current_life.姓名": "god", "current_life.灵石": 123,
	})
	if s["username"] != "ordinary" || s["modifier_mode"] != false || s["modifier_allowed"] != false {
		t.Fatal("model enabled privileges")
	}
	if s["unchecked_rounds_count"] != 2 || len(stringSlice(s["internal_history"])) != 0 {
		t.Fatal("protected state overwritten")
	}
	if mapValue(s["current_life"])["姓名"] != "god" {
		t.Fatal("ordinary character fields should remain flexible")
	}
}

func TestGodRequiresExplicitCommandAndCanEditCharacter(t *testing.T) {
	app, st := testApp(t)
	token, err := st.ProvisionGod()
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.Authenticate(token)
	if err != nil {
		t.Fatal(err)
	}
	s, err := app.game.Init(id)
	if err != nil {
		t.Fatal(err)
	}
	if s["username"] != "god" || !boolValue(s["modifier_allowed"]) || boolValue(s["modifier_mode"]) {
		t.Fatal("god must start with modifier disabled")
	}
	if err := app.game.BeginAction(id, "__modifier_update__", map[string]any{"opportunities_remaining": 25}); err == nil {
		t.Fatal("god updated before command")
	}
	if err := app.game.BeginAction(id, modifierCommand, nil); err != nil {
		t.Fatal(err)
	}
	life := map[string]any{"姓名": "林间客", "生命值": float64(90), "灵石": float64(888), "属性": map[string]any{"根骨": float64(75)}, "物品": []any{map[string]any{"名称": "回春丹", "数量": float64(2)}}, "状态效果": []any{"安神"}, "自定义": map[string]any{"好感": float64(10)}}
	if err := app.game.BeginAction(id, "__modifier_update__", map[string]any{"current_life": life}); err != nil {
		t.Fatal(err)
	}
	stored, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stored["current_life"], life) {
		t.Fatalf("nested character changes were not persisted: %#v", stored["current_life"])
	}
	if err := app.game.BeginAction(id, modifierCommand, nil); err != nil {
		t.Fatal(err)
	}
	if err := app.game.BeginAction(id, "__modifier_update__", map[string]any{"current_life": nil}); err == nil {
		t.Fatal("god updated after disabling command")
	}
	if _, err := st.ProvisionGod(); err == nil {
		t.Fatal("second provisioning replaced god")
	}
	if id2, err := st.Authenticate(token); err != nil || id2 != id {
		t.Fatal("original god credential changed")
	}
}

func TestRegistrationCannotClaimGod(t *testing.T) {
	app, st := testApp(t)
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/register", strings.NewReader(`{"username":"god","modifier_mode":true,"role":"admin"}`))
	app.ServeHTTP(w, r)
	if w.Code != 201 {
		t.Fatal(w.Code)
	}
	var account map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &account); err != nil {
		t.Fatal(err)
	}
	god, err := st.IsGod(account["username"])
	if err != nil || god {
		t.Fatalf("public registration claimed god: %v", err)
	}
	if _, err := st.Authenticate("god"); err == nil {
		t.Fatal("god is a name, not a password")
	}
}

func TestExistingDatabaseUsernameMigrationPreservesProgress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`CREATE TABLE users(id TEXT PRIMARY KEY,token_hash TEXT NOT NULL UNIQUE,created_at INTEGER NOT NULL); CREATE TABLE sessions(user_id TEXT PRIMARY KEY,state_json BLOB NOT NULL,last_modified REAL NOT NULL); INSERT INTO users VALUES('old-user','digest',1); INSERT INTO sessions VALUES('old-user','{"opportunities_remaining":7,"current_life":{"姓名":"存档旅人"}}',1);`)
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s, err := st.GetSession("old-user")
	if err != nil {
		t.Fatal(err)
	}
	if s["username"] != "old-user" || intValue(s["opportunities_remaining"], 0) != 7 || mapValue(s["current_life"])["姓名"] != "存档旅人" {
		t.Fatal("migration changed existing progress")
	}
}

func TestWebSocketRejectsOrdinaryModifierRequests(t *testing.T) {
	app, st := testApp(t)
	id, token, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(app)
	defer ts.Close()
	headers := http.Header{"Cookie": []string{"player_key=" + token}, "Origin": []string{ts.URL}}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(ts.URL, "http")+"/api/ws", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	_, body, err := conn.ReadMessage()
	if err != nil {
		t.Fatal(err)
	}
	reader, err := gzip.NewReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(reader)
	reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	var initial struct {
		Data Session `json:"data"`
	}
	if err := json.Unmarshal(raw, &initial); err != nil {
		t.Fatal(err)
	}
	if boolValue(initial.Data["modifier_allowed"]) || boolValue(initial.Data["modifier_mode"]) {
		t.Fatal("WS exposed modifier mode to ordinary user")
	}
	for _, action := range []string{modifierCommand, "__modifier_update__"} {
		if err := conn.WriteJSON(map[string]any{"action": action, "username": "god", "state_data": map[string]any{"current_life": nil, "modifier_mode": true}}); err != nil {
			t.Fatal(err)
		}
		var response map[string]any
		if err := conn.ReadJSON(&response); err != nil {
			t.Fatal(err)
		}
		if response["type"] != "error" || !strings.Contains(stringValue(response["detail"]), "仅用户名为 god") {
			t.Fatalf("unexpected rejection: %#v", response)
		}
	}
}
