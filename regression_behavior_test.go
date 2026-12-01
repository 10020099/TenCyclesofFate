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

// Regression cases reproduced during the full application review.
func TestRegressionChineseTokenEstimate(t *testing.T) {
	if got := estimateTokens("中文测试"); got != 8 {
		t.Fatalf("Chinese estimator got %d, documented rule requires 8", got)
	}
}
func TestRegressionUTF8Truncation(t *testing.T) {
	if got := truncate("中文测试", 4); !utf8.ValidString(got) {
		t.Fatalf("byte truncation splits a Chinese rune: %q", got)
	}
}
func TestRegressionImageGenerationDoesNotBlockPlayer(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	s, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	s["is_in_trial"] = true
	s["current_life"] = map[string]any{"姓名": "audit"}
	if err := app.game.save(id, s); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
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
	imageDone := make(chan struct{})
	go func() { app.game.delayedImage(id, floatValue(s["last_modified"])); close(imageDone) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("image task did not start")
	}
	commandDone := make(chan error, 1)
	go func() { commandDone <- app.game.BeginAction(id, modifierCommand, nil) }()
	blocked := false
	select {
	case <-commandDone:
	case <-time.After(150 * time.Millisecond):
		blocked = true
	}
	close(release)
	<-imageDone
	if blocked {
		<-commandDone
		t.Fatal("a pending image API request blocks even an ordinary user's rejection/next action behind the player mutex")
	}
}
func TestRegressionConcurrentActionRejectedInsteadOfQueued(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	release := make(chan struct{})
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			close(started)
			<-release
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": `{"narrative":"audit response","state_update":{"is_in_trial":true,"opportunities_remaining":9,"current_life":{"姓名":"audit"}}}`}}}})
	}))
	defer up.Close()
	app.game.ai.settings.OpenAIKey = "mock"
	app.game.ai.settings.OpenAIBaseURL = up.URL
	app.game.settings.OpenAIModel = "mock-game"
	if err := app.game.BeginAction(id, "开始试炼", nil); err != nil {
		t.Fatal(err)
	}
	<-started
	second := make(chan error, 1)
	go func() { second <- app.game.BeginAction(id, "我观察四周", nil) }()
	time.Sleep(70 * time.Millisecond)
	close(release)
	secondErr := <-second
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s, _ := st.GetSession(id)
		if !boolValue(s["is_processing"]) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if secondErr == nil {
		t.Fatalf("second action received during first AI call was accepted and queued; API calls=%d", calls.Load())
	}
}
func TestRegressionUnauthorizedCrossOriginInitRejected(t *testing.T) {
	app, st := testApp(t)
	_, token, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/game/init", nil)
	request.AddCookie(&http.Cookie{Name: "player_key", Value: token})
	request.Header.Set("Origin", "https://unrelated.invalid")
	recorder := httptest.NewRecorder()
	app.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("authenticated cross-origin state-changing init returned %d, expected 403", recorder.Code)
	}
}
func TestRegressionAIErrorRetries(t *testing.T) {
	var calls atomic.Int32
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":"invalid credential"}`))
	}))
	defer up.Close()
	client := newAIClient(Settings{OpenAIKey: "mock", OpenAIBaseURL: up.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	_, err := client.Chat(ctx, "test", nil, "mock", true)
	if err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatalf("unexpected result %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("permanent authentication error retried %d times", calls.Load())
	}
}
func TestRegressionMissingKeyActionUnlocksAfterFailure(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	if err := app.game.BeginAction(id, "开始试炼", nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		s, err := st.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		if !boolValue(s["is_processing"]) {
			if intValue(s["opportunities_remaining"], 0) != 10 {
				t.Fatal("failed opening consumed opportunities")
			}
			if !strings.Contains(strings.Join(asStrings(s["display_history"]), "\n"), "天机紊乱") {
				t.Fatal("failure feedback missing")
			}
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("failed model call left is_processing stuck")
}
