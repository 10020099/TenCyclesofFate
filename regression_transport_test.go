package main

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestRegressionLargeCharacterFormSave(t *testing.T) {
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
	server := httptest.NewServer(app)
	defer server.Close()
	headers := http.Header{"Cookie": []string{"player_key=" + token}, "Origin": []string{server.URL}}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	life := map[string]any{"姓名": "长篇角色", "故事事件": []any{strings.Repeat("旧梦往事", 1800)}, "灵石": 12}
	body, _ := json.Marshal(map[string]any{"action": "__modifier_update__", "state_data": map[string]any{"current_life": life}})
	if err := conn.WriteMessage(websocket.TextMessage, body); err != nil {
		t.Fatal(err)
	}
	kind, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatalf("character form save of %d bytes disconnects instead of saving: %v", len(body), err)
	}
	if kind == websocket.BinaryMessage {
		zr, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		defer zr.Close()
		raw, err := io.ReadAll(zr)
		if err != nil {
			t.Fatal(err)
		}
		var response struct {
			Data Session `json:"data"`
		}
		if err := json.Unmarshal(raw, &response); err != nil {
			t.Fatal(err)
		}
		if mapValue(response.Data["current_life"])["姓名"] != "长篇角色" {
			t.Fatal("saved character not echoed")
		}
	} else {
		t.Fatalf("unexpected response: %s", data)
	}
}

func TestRegressionOversizedModifierReturnsErrorWithoutDisconnect(t *testing.T) {
	app, st := testApp(t)
	key, err := st.ProvisionGod()
	if err != nil {
		t.Fatal(err)
	}
	id, err := st.Authenticate(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	if err := app.game.BeginAction(id, modifierCommand, nil); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(app)
	defer server.Close()
	headers := http.Header{"Cookie": []string{"player_key=" + key}, "Origin": []string{server.URL}}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/ws", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, _, err := conn.ReadMessage(); err != nil {
		t.Fatal(err)
	}
	for _, body := range [][]byte{[]byte("{malformed"), []byte(strings.Repeat(" ", maxSocketMessageBytes+1))} {
		if err := conn.WriteMessage(websocket.TextMessage, body); err != nil {
			t.Fatal(err)
		}
		var response map[string]any
		if err := conn.ReadJSON(&response); err != nil {
			t.Fatal("invalid message disconnected client:", err)
		}
		if response["type"] != "error" {
			t.Fatalf("expected error response: %#v", response)
		}
	}
	if err := conn.WriteJSON(map[string]any{"action": "__modifier_update__", "state_data": map[string]any{"opportunities_remaining": 42}}); err != nil {
		t.Fatal(err)
	}
	_, data, err := conn.ReadMessage()
	if err != nil {
		t.Fatal("socket not usable after validation failure:", err)
	}
	zr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	var message struct {
		Data Session `json:"data"`
	}
	if err := json.Unmarshal(raw, &message); err != nil {
		t.Fatal(err)
	}
	if intValue(message.Data["opportunities_remaining"], 0) != 42 {
		t.Fatal("valid save failed after rejected payload")
	}
}
