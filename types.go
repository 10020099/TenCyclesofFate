package main

import (
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Settings struct {
	Host, Port, DatabasePath              string
	OpenAIKey, OpenAIBaseURL              string
	OpenAIModel, CheatModel               string
	ImageModel, ImageBaseURL, ImageAPIKey string
	ImageIdleSeconds                      int
	MaxContextTokens                      int
}

func loadSettings() Settings {
	// Keep compatibility with the existing backend/.env without adding a dotenv dependency.
	loadDotEnv(filepath.Join("backend", ".env"))
	get := func(key, fallback string) string {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
		return fallback
	}
	return Settings{
		Host: get("HOST", "127.0.0.1"), Port: get("PORT", "8000"),
		DatabasePath:  get("GAME_DATABASE", "game_data/game.db"),
		OpenAIKey:     get("OPENAI_API_KEY", ""),
		OpenAIBaseURL: strings.TrimRight(get("OPENAI_BASE_URL", "https://api.openai.com/v1"), "/"),
		OpenAIModel:   get("OPENAI_MODEL", "ZhipuAI/GLM-5.3-Flash"),
		CheatModel:    get("OPENAI_MODEL_CHEAT_CHECK", get("OPENAI_MODEL", "ZhipuAI/GLM-5.3-Flash")),
		ImageModel:    get("IMAGE_GEN_MODEL", ""), ImageBaseURL: strings.TrimRight(get("IMAGE_GEN_BASE_URL", ""), "/"),
		ImageAPIKey:      get("IMAGE_GEN_API_KEY", ""),
		ImageIdleSeconds: envInt("IMAGE_GEN_IDLE_SECONDS", 10),
		MaxContextTokens: envInt("MAX_CONTEXT_TOKENS", 200000),
	}
}

func loadDotEnv(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(strings.TrimSuffix(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}

func envInt(key string, fallback int) int {
	v, err := strconvAtoi(strings.TrimSpace(os.Getenv(key)))
	if err != nil {
		return fallback
	}
	return v
}

func strconvAtoi(s string) (int, error) { return strconv.Atoi(s) }

type Session map[string]any

type ChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type Store struct{ db *sql.DB }

// API/game request payloads are intentionally decoded into generic JSON values;
// current_life is an extensible, model-authored object.
type ClientMessage struct {
	Action    string         `json:"action"`
	StateData map[string]any `json:"state_data"`
}

type AIResult struct {
	Narrative   string         `json:"narrative"`
	StateUpdate map[string]any `json:"state_update"`
	RollRequest map[string]any `json:"roll_request"`
}

type RollEvent struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	Target     int    `json:"target"`
	Sides      int    `json:"sides"`
	Result     int    `json:"result"`
	Outcome    string `json:"outcome"`
	ResultText string `json:"result_text"`
}

func stringValue(v any) string { s, _ := v.(string); return s }
func boolValue(v any) bool     { b, _ := v.(bool); return b }
func floatValue(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case json.Number:
		f, _ := n.Float64()
		return f
	}
	return 0
}
func intValue(v any, fallback int) int {
	switch n := v.(type) {
	case int:
		return n
	case int64:
		return int(n)
	case float64:
		return int(n)
	case json.Number:
		i, err := n.Int64()
		if err == nil {
			return int(i)
		}
	}
	return fallback
}
func mapValue(v any) map[string]any { m, _ := v.(map[string]any); return m }
func stringSlice(v any) []any       { a, _ := v.([]any); return a }
func toJSON(v any) []byte           { b, _ := json.Marshal(v); return b }
func cloneMap(m map[string]any) map[string]any {
	b := toJSON(m)
	var c map[string]any
	_ = json.Unmarshal(b, &c)
	if c == nil {
		return map[string]any{}
	}
	return c
}
func withoutInternal(s Session) Session {
	c := cloneMap(s)
	delete(c, "internal_history")
	return Session(c)
}
func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
func randomToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}
func randomID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
func timestamp() float64 { return float64(time.Now().UnixNano()) / 1e9 }
