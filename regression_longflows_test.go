package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestRegressionPunishmentTransitions(t *testing.T) {
	for _, level := range []string{"轻度亵渎", "重度渎道"} {
		t.Run(level, func(t *testing.T) {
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
			s["current_life"] = map[string]any{"姓名": "test"}
			s["pending_punishment"] = map[string]any{"level": level, "reason": "mock verdict"}
			if err := st.SaveSession(id, s); err != nil {
				t.Fatal(err)
			}
			if err := app.game.BeginAction(id, "我继续前行", nil); err != nil {
				t.Fatal(err)
			}
			s, err = st.GetSession(id)
			if err != nil {
				t.Fatal(err)
			}
			if s["pending_punishment"] != nil || s["current_life"] != nil || boolValue(s["is_in_trial"]) {
				t.Fatal("punishment did not end life and clear pending state")
			}
			if level == "重度渎道" && (!boolValue(s["daily_success_achieved"]) || intValue(s["opportunities_remaining"], 0) != -10) {
				t.Fatal("severe punishment flags incorrect")
			}
		})
	}
}
func TestRegressionHistoryCompressionPersists(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "【今世】角色在竹林，灵石三枚，已结识行医者。"}}}})
	}))
	defer up.Close()
	app.game.settings.MaxContextTokens = 1000
	app.game.ai.settings.OpenAIKey = "mock"
	app.game.ai.settings.OpenAIBaseURL = up.URL
	s, _ := st.GetSession(id)
	for i := 0; i < 12; i++ {
		appendAny(s, "internal_history", map[string]any{"role": "user", "content": strings.Repeat("既往剧情", 120)})
	}
	count := len(stringSlice(s["internal_history"]))
	if !app.game.compress(context.Background(), id, s) {
		t.Fatal("compression not performed")
	}
	if err := st.SaveSession(id, s); err != nil {
		t.Fatal(err)
	}
	restored, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if stringValue(restored["story_summary"]) == "" || len(stringSlice(restored["internal_history"])) >= count {
		t.Fatal("compressed history not retained")
	}
}
func TestRegressionPeriodicCheatResetsCounter(t *testing.T) {
	app, st := testApp(t)
	id, _, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.game.Init(id); err != nil {
		t.Fatal(err)
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": "<verdict><level>轻度亵渎</level><reason>mock flag</reason></verdict>"}}}})
	}))
	defer up.Close()
	app.game.ai.settings.OpenAIKey = "mock"
	app.game.ai.settings.OpenAIBaseURL = up.URL
	s, _ := st.GetSession(id)
	s["unchecked_rounds_count"] = 5
	s["is_processing"] = true
	appendAny(s, "internal_history", map[string]any{"role": "user", "content": "我测试输入"})
	app.game.finish(id, s)
	restored, err := st.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if boolValue(restored["is_processing"]) || intValue(restored["unchecked_rounds_count"], -1) != 0 {
		t.Fatal("check did not clear processing and counter")
	}
	if mapValue(restored["pending_punishment"])["level"] != "轻度亵渎" {
		t.Fatal("flag was not retained")
	}
}
func TestRegressionRequestCancellationIsPrompt(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(time.Second):
		}
	}))
	defer up.Close()
	client := newAIClient(Settings{OpenAIKey: "mock", OpenAIBaseURL: up.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := client.Chat(ctx, "test", nil, "mock", true)
	if err == nil || time.Since(start) > 300*time.Millisecond {
		t.Fatal("request cancellation did not release the caller promptly")
	}
}
func TestRegressionRestartPreservesProgress(t *testing.T) {
	path := t.TempDir() + "/restart.db"
	st, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	id, token, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	s := Session{"opportunities_remaining": 4, "is_in_trial": true, "current_life": map[string]any{"姓名": "old character", "灵石": 23}, "display_history": []any{"story"}, "internal_history": []any{}}
	if err := st.SaveSession(id, s); err != nil {
		t.Fatal(err)
	}
	st.Close()
	next, err := openStore(path)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	user, err := next.Authenticate(token)
	if err != nil || user != id {
		t.Fatal("key lost on restart")
	}
	restored, err := next.GetSession(id)
	if err != nil {
		t.Fatal(err)
	}
	if intValue(restored["opportunities_remaining"], 0) != 4 || mapValue(restored["current_life"])["姓名"] != "old character" {
		t.Fatal("progress lost on restart")
	}
}
