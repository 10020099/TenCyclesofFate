package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Opt-in loopback fixture for visual browser QA. Uses a temporary database,
// synthetic identities and no AI key. It is not included in production builds.
func TestModifierBrowserHarness(t *testing.T) {
	dir := os.Getenv("TENCYCLES_UI_FIXTURE")
	if dir == "" {
		t.Skip("interactive local browser fixture not requested")
	}
	app, st := testApp(t)
	godKey, err := st.ProvisionGod()
	if err != nil {
		t.Fatal(err)
	}
	godID, err := st.Authenticate(godKey)
	if err != nil {
		t.Fatal(err)
	}
	regularID, regularKey, err := st.Register()
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{godID, regularID} {
		if _, err := app.game.Init(id); err != nil {
			t.Fatal(err)
		}
		s, err := st.GetSession(id)
		if err != nil {
			t.Fatal(err)
		}
		s["is_in_trial"] = true
		s["opportunities_remaining"] = 9
		s["current_life"] = map[string]any{
			"姓名": "林间客", "性别": "女", "生命值": 80, "最大生命值": 120, "灵石": 10,
			"外貌": "青衫竹杖，眉间一点朱砂。", "位置": "江南竹林",
			"属性":   map[string]any{"根骨": 50, "悟性": 60, "气运": 45},
			"物品":   []any{map[string]any{"名称": "回春丹", "数量": 2, "描述": "随身携带的药物", "品质": "上品"}},
			"状态效果": []any{"轻伤"}, "故事事件": []any{"初入竹林"},
			"特殊资料": map[string]any{"伙伴": map[string]any{"好感": 30}, "隐藏线索": nil, "是否结缘": false},
		}
		if err := st.SaveSession(id, s); err != nil {
			t.Fatal(err)
		}
	}
	serve := func(token string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Header.Set("Cookie", "player_key="+token)
			app.ServeHTTP(w, r)
		}))
	}
	godServer := serve(godKey)
	defer godServer.Close()
	regularServer := serve(regularKey)
	defer regularServer.Close()
	urls, _ := json.Marshal(map[string]string{"god": godServer.URL, "ordinary": regularServer.URL})
	if err := os.WriteFile(filepath.Join(dir, "urls.json"), urls, 0600); err != nil {
		t.Fatal(err)
	}
	deadline := time.NewTimer(12 * time.Minute)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-deadline.C:
			return
		case <-tick.C:
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				return
			}
		}
	}
}
