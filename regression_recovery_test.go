package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"
)

func TestRegressionUTF8BoundariesForHeadAndTail(t *testing.T) {
	for _, text := range []string{"中文测试", "梦境🌙abc", "abc", ""} {
		for limit := -1; limit <= len(text)+1; limit++ {
			if got := truncate(text, limit); !utf8.ValidString(got) {
				t.Fatalf("invalid prefix limit=%d: %q", limit, got)
			}
			if got := tailText(text, limit); !utf8.ValidString(got) {
				t.Fatalf("invalid suffix limit=%d: %q", limit, got)
			}
		}
	}
	if estimateTokens("中文ab") != 5 {
		t.Fatal("mixed-language token estimate is inconsistent")
	}
}

func TestRegressionPermanentAIErrorsDoNotRetry(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404, 422} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var calls atomic.Int32
			up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				w.WriteHeader(status)
				_, _ = w.Write([]byte(`{"error":"permanent mock failure"}`))
			}))
			defer up.Close()
			client := newAIClient(Settings{OpenAIKey: "mock", OpenAIBaseURL: up.URL})
			_, err := client.Chat(context.Background(), "test", nil, "mock", true)
			if err == nil || calls.Load() != 1 {
				t.Fatalf("status %d: calls=%d error=%v", status, calls.Load(), err)
			}
		})
	}
}

func TestRegressionTransientAIErrorRetriesAndRecovers(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(429)
			_, _ = w.Write([]byte(`{"error":"busy"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": `{"narrative":"恢复成功","state_update":{}}`}}}})
	}))
	defer up.Close()
	client := newAIClient(Settings{OpenAIKey: "mock", OpenAIBaseURL: up.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	response, err := client.Chat(ctx, "test", nil, "mock", true)
	if err != nil || calls.Load() != 2 || !strings.Contains(response, "恢复成功") {
		t.Fatalf("retry failed: calls=%d error=%v", calls.Load(), err)
	}
}

func TestRegressionRefreshDuringActionDoesNotClearBusyState(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": `{"narrative":"完成","state_update":{"is_in_trial":true}}`}}}})
	}))
	defer up.Close()
	app.game.ai.settings.OpenAIKey = "mock"
	app.game.ai.settings.OpenAIBaseURL = up.URL
	if err := app.game.BeginAction(id, "开始试炼", nil); err != nil {
		t.Fatal(err)
	}
	<-started
	refreshed := make(chan Session, 1)
	go func() { state, _ := app.game.Init(id); refreshed <- state }()
	var snapshot Session
	select {
	case snapshot = <-refreshed:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("refresh waits for model instead of returning saved state")
	}
	if !boolValue(snapshot["is_processing"]) {
		close(release)
		t.Fatal("refresh prematurely cleared processing state")
	}
	if err := app.game.BeginAction(id, "我继续前行", nil); err == nil {
		close(release)
		t.Fatal("refresh let a duplicate action start")
	}
	close(release)
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if _, running := app.game.active.Load(id); !running {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("action did not complete")
}

func TestRegressionStaleImageCannotOverwriteNewState(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	s, _ := st.GetSession(id)
	s["is_in_trial"] = true
	s["current_life"] = map[string]any{"灵石": 1}
	if err := app.game.save(id, s); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "[Generated Image](data:image/png;base64,AAAA)"}}}})
	}))
	defer up.Close()
	app.game.settings.ImageIdleSeconds = 1
	app.game.ai.settings.ImageModel = "mock-image"
	app.game.ai.settings.ImageAPIKey = "mock"
	app.game.ai.settings.ImageBaseURL = up.URL
	done := make(chan struct{})
	go func() { app.game.delayedImage(id, floatValue(s["last_modified"])); close(done) }()
	<-started
	lock := app.game.playerLock(id)
	lock.Lock()
	fresh, _ := st.GetSession(id)
	fresh["current_life"] = map[string]any{"灵石": 99}
	err = app.game.save(id, fresh)
	lock.Unlock()
	close(release)
	<-done
	if err != nil {
		t.Fatal(err)
	}
	stored, _ := st.GetSession(id)
	if intValue(mapValue(stored["current_life"])["灵石"], 0) != 99 {
		t.Fatal("image task overwrote newer state")
	}
	if strings.Contains(strings.Join(asStrings(stored["display_history"]), "\n"), "![场景插画]") {
		t.Fatal("obsolete image attached to a different scene")
	}
}

func TestRegressionAllCookieMutationsCheckOrigin(t *testing.T) {
	app, st := testApp(t)
	_, key, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	for _, endpoint := range []string{"/api/register", "/api/login", "/api/logout", "/api/game/init"} {
		r := httptest.NewRequest(http.MethodPost, endpoint, strings.NewReader(`{"key":"mock"}`))
		r.AddCookie(&http.Cookie{Name: "player_key", Value: key})
		r.Header.Set("Origin", "https://unrelated.invalid")
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || len(w.Result().Cookies()) > 0 {
			t.Fatalf("endpoint %s: status=%d cookie side effect", endpoint, w.Code)
		}
	}
}

func TestRegressionSettlementDoesNotPromiseAutomaticDailyReset(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	s, _ := st.GetSession(id)
	if err := app.game.completeSettlement(id, s, 1); err != nil {
		t.Fatal(err)
	}
	text := strings.Join(asStrings(s["display_history"]), "\n")
	if strings.Contains(text, "明日此时") || !strings.Contains(text, "不会因跨日登录自动重置") {
		t.Fatal("outdated daily-reset promise in settlement")
	}
}
