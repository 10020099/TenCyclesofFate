package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

type AIClient struct {
	settings Settings
	http     *http.Client
}

func newAIClient(s Settings) *AIClient {
	return &AIClient{settings: s, http: &http.Client{Timeout: 180 * time.Second}}
}

type chatRequest struct {
	Model          string            `json:"model"`
	Messages       []ChatMessage     `json:"messages"`
	ResponseFormat map[string]string `json:"response_format,omitempty"`
}
type chatResponse struct {
	Choices []struct {
		Message ChatMessage `json:"message"`
	} `json:"choices"`
}

func (c *AIClient) Chat(ctx context.Context, prompt string, history []ChatMessage, model string, forceJSON bool) (string, error) {
	if c.settings.OpenAIKey == "" {
		return "", errors.New("OPENAI_API_KEY is not configured in backend/.env or environment")
	}
	messages := append([]ChatMessage(nil), history...)
	messages = append(messages, ChatMessage{Role: "user", Content: prompt})
	// Conservative emergency cap; the game-level summarizer handles normal context management.
	for len(messages) > 2 && messageBytes(messages) > 400_000 {
		messages = append(messages[:1], messages[2:]...)
	}
	models := []string{model}
	if strings.Contains(model, ",") {
		models = nil
		for _, m := range strings.Split(model, ",") {
			if m = strings.TrimSpace(m); m != "" {
				models = append(models, m)
			}
		}
	}
	if len(models) == 0 {
		models = []string{c.settings.OpenAIModel}
	}
	var last error
	for attempt := 0; attempt < 4; attempt++ {
		selected := models[attempt%len(models)]
		body := chatRequest{Model: selected, Messages: messages}
		if forceJSON {
			body.ResponseFormat = map[string]string{"type": "json_object"}
		}
		encoded, err := json.Marshal(body)
		if err != nil {
			return "", err
		}
		url := c.settings.OpenAIBaseURL + "/chat/completions"
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(encoded))
		if err != nil {
			return "", err
		}
		req.Header.Set("Authorization", "Bearer "+c.settings.OpenAIKey)
		req.Header.Set("Content-Type", "application/json")
		resp, err := c.http.Do(req)
		if err == nil {
			data, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
			_ = resp.Body.Close()
			if readErr != nil {
				err = readErr
			} else if resp.StatusCode < 200 || resp.StatusCode >= 300 {
				err = fmt.Errorf("AI service HTTP %d: %s", resp.StatusCode, truncate(string(data), 1000))
				if !retryableAIStatus(resp.StatusCode) {
					return "", err
				}
			} else {
				var result chatResponse
				if e := json.Unmarshal(data, &result); e != nil {
					err = fmt.Errorf("decode AI response: %w", e)
				} else if len(result.Choices) == 0 || strings.TrimSpace(result.Choices[0].Message.Content) == "" {
					err = errors.New("AI service returned an empty response")
				} else {
					content := strings.TrimSpace(result.Choices[0].Message.Content)
					if i := strings.LastIndex(content, "</think>"); i >= 0 {
						content = strings.TrimSpace(content[i+len("</think>"):])
					}
					return content, nil
				}
			}
		}
		last = err
		if attempt < 3 {
			delay := time.Duration(1<<attempt)*time.Second + time.Duration(rand.IntN(1000))*time.Millisecond
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(delay):
			}
		}
	}
	return "", fmt.Errorf("AI request failed after retries: %w", last)
}
func messageBytes(messages []ChatMessage) int {
	n := 0
	for _, m := range messages {
		n += len(m.Content)
	}
	return n
}

// The limits are UTF-8 bytes, rounded down to a valid character boundary.
func truncate(s string, n int) string {
	if n < 0 {
		n = 0
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}
func tailText(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	start := len(s) - n
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}
func retryableAIStatus(status int) bool {
	return status == http.StatusRequestTimeout || status == http.StatusTooManyRequests || status >= 500
}

func (c *AIClient) GenerateImage(ctx context.Context, prompt string) (string, error) {
	if c.settings.ImageModel == "" {
		return "", errors.New("image generation disabled")
	}
	key := c.settings.ImageAPIKey
	if key == "" {
		key = c.settings.OpenAIKey
	}
	if key == "" {
		return "", errors.New("no image API key configured")
	}
	base := c.settings.ImageBaseURL
	if base == "" {
		base = c.settings.OpenAIBaseURL
	}
	body := map[string]any{"model": c.settings.ImageModel, "messages": []ChatMessage{{Role: "user", Content: prompt}}}
	encoded, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("image API HTTP %d: %s", resp.StatusCode, truncate(string(data), 500))
	}
	var result chatResponse
	if err := json.Unmarshal(data, &result); err != nil {
		return "", err
	}
	if len(result.Choices) == 0 {
		return "", errors.New("empty image API response")
	}
	content := result.Choices[0].Message.Content
	start := strings.Index(content, "data:image/")
	if start < 0 {
		return "", errors.New("image response contains no data URL")
	}
	end := strings.IndexAny(content[start:], ") \n\r\t")
	if end >= 0 {
		content = content[start : start+end]
	} else {
		content = content[start:]
	}
	return content, nil
}
