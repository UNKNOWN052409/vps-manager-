// Package hermes provides an optional LLM adapter for Fabric.
//
// Hermes is behind the auth permission boundary — every request must come from
// an authenticated session with the "hermes" permission role. Without an
// API key configured, Hermes returns an explicit "not configured" error.
//
// Fabric works fully without Hermes. This is an optional add-on for users
// who want AI-assisted planning, natural-language intent parsing, or smart
// explanations. All core functionality (scoring, scheduling, execution, trace)
// is deterministic, offline, and hermetic.
//
// Usage:
//
//	hermes.New(config)  →  Adapter ready
//	adapter.Ask(ctx, prompt)  →  LLM response (if configured + permitted)
package hermes

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ── Configuration ──

// Config holds Hermes adapter options.
// An empty provider with no API key means Hermes is disabled.
type Config struct {
	// Provider is the LLM backend ("openai", "anthropic", "ollama", or "").
	Provider string

	// APIKey is the authentication token for the provider.
	APIKey string

	// Model is the model name (e.g., "gpt-4o", "claude-3-opus", "llama3").
	// Empty means use the provider default.
	Model string

	// BaseURL overrides the default API endpoint for the provider.
	// Useful for self-hosted backends or proxies.
	BaseURL string

	// MaxTokens limits the response length.
	MaxTokens int

	// Timeout is the per-request timeout.
	Timeout time.Duration
}

// DefaultConfig returns a disabled Hermes config.
func DefaultConfig() Config {
	return Config{
		Provider:  "",
		APIKey:    "",
		Model:     "",
		BaseURL:   "",
		MaxTokens: 1024,
		Timeout:   30 * time.Second,
	}
}

// Enabled reports whether the adapter is configured to make LLM calls.
func (c Config) Enabled() bool {
	return c.Provider != "" && c.APIKey != ""
}

// ── Permission Boundary ──

// HermesPermission is the role required to use Hermes.
const HermesPermission = "hermes"

// ── Adapter ──

// Adapter is the Hermes LLM adapter, gated behind auth permissions.
type Adapter struct {
	mu     sync.RWMutex
	config Config
	client *http.Client
}

// New creates a Hermes adapter. If the config is empty/disabled, the adapter
// returns ErrNotConfigured for all calls.
func New(cfg Config) *Adapter {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 1024
	}
	return &Adapter{
		config: cfg,
		client: &http.Client{Timeout: cfg.Timeout},
	}
}

// UpdateConfig replaces the adapter configuration at runtime.
// Useful for hot-reloading API keys without restarting the Core.
func (a *Adapter) UpdateConfig(cfg Config) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if cfg.Timeout <= 0 {
		cfg.Timeout = 30 * time.Second
	}
	if cfg.MaxTokens <= 0 {
		cfg.MaxTokens = 1024
	}
	a.client.CloseIdleConnections()
	a.config = cfg
	a.client = &http.Client{Timeout: cfg.Timeout}
}

// ErrNotConfigured is returned when Hermes has no provider or API key set.
var ErrNotConfigured = fmt.Errorf("Hermes not configured: set provider and API key")

// ErrNoPermission is returned when the caller lacks the hermes permission.
var ErrNoPermission = fmt.Errorf("Hermes permission denied: caller lacks %q role", HermesPermission)

// CheckPermission reports whether the given roles include Hermes access.
func CheckPermission(roles []string) bool {
	for _, r := range roles {
		if r == "admin" || r == HermesPermission {
			return true
		}
	}
	return false
}

// ── API ──

// Ask sends a prompt to the configured LLM and returns the response.
// Returns ErrNotConfigured if no provider/API key is set.
// Returns ErrNoPermission if the caller's roles don't include hermes access.
func (a *Adapter) Ask(ctx context.Context, prompt string, callerRoles []string) (string, error) {
	if !CheckPermission(callerRoles) {
		return "", ErrNoPermission
	}

	a.mu.RLock()
	cfg := a.config
	a.mu.RUnlock()

	if !cfg.Enabled() {
		return "", ErrNotConfigured
	}

	switch cfg.Provider {
	case "openai", "":
		return a.askOpenAI(ctx, prompt, cfg)
	case "anthropic":
		return a.askAnthropic(ctx, prompt, cfg)
	case "ollama":
		return a.askOllama(ctx, prompt, cfg)
	default:
		return "", fmt.Errorf("unsupported provider: %s", cfg.Provider)
	}
}

// ── OpenAI Backend ──

type openAIRequest struct {
	Model       string          `json:"model"`
	Messages    []openAIMessage `json:"messages"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Temperature float64         `json:"temperature,omitempty"`
}

type openAIMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type openAIResponse struct {
	Choices []struct {
		Message openAIMessage `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (a *Adapter) askOpenAI(ctx context.Context, prompt string, cfg Config) (string, error) {
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = "https://api.openai.com/v1"
	}
	baseURL = strings.TrimRight(baseURL, "/")

	model := cfg.Model
	if model == "" {
		model = "gpt-4o-mini"
	}

	body := openAIRequest{
		Model: model,
		Messages: []openAIMessage{
			{Role: "system", Content: "You are Hermes, the optional LLM assistant for Fabric. Answer concisely and accurately."},
			{Role: "user", Content: prompt},
		},
		MaxTokens:   cfg.MaxTokens,
		Temperature: 0.7,
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("hermes openai marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("hermes openai request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+cfg.APIKey)

	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("hermes openai: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("hermes openai read: %w", err)
	}

	var result openAIResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("hermes openai decode: %w", err)
	}

	if result.Error != nil {
		return "", fmt.Errorf("hermes openai: %s", result.Error.Message)
	}

	if len(result.Choices) == 0 {
		return "", fmt.Errorf("hermes openai: empty response")
	}

	return strings.TrimSpace(result.Choices[0].Message.Content), nil
}

// ── Anthropic Backend ──

type anthropicRequest struct {
	Model     string             `json:"model"`
	Messages  []anthropicMessage `json:"messages"`
	MaxTokens int                `json:"max_tokens"`
}

type anthropicMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type anthropicResponse struct {
	Content []struct {
		Text string `json:"text"`
	} `json:"content"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func (a *Adapter) askAnthropic(ctx context.Context, prompt string, cfg Config) (string, error) {
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = "https://api.anthropic.com/v1"
	}
	baseURL = strings.TrimRight(baseURL, "/")

	model := cfg.Model
	if model == "" {
		model = "claude-3-haiku-20240307"
	}

	body := anthropicRequest{
		Model: model,
		Messages: []anthropicMessage{
			{Role: "user", Content: prompt},
		},
		MaxTokens: cfg.MaxTokens,
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("hermes anthropic marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/messages", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("hermes anthropic request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("x-api-key", cfg.APIKey)
	req.Header.Set("anthropic-version", "2023-06-01")

	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("hermes anthropic: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("hermes anthropic read: %w", err)
	}

	var result anthropicResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("hermes anthropic decode: %w", err)
	}

	if result.Error != nil {
		return "", fmt.Errorf("hermes anthropic: %s", result.Error.Message)
	}

	if len(result.Content) == 0 {
		return "", fmt.Errorf("hermes anthropic: empty response")
	}

	return strings.TrimSpace(result.Content[0].Text), nil
}

// ── Ollama Backend (self-hosted) ──

type ollamaRequest struct {
	Model  string `json:"model"`
	Prompt string `json:"prompt"`
	Stream bool   `json:"stream"`
}

type ollamaResponse struct {
	Response string `json:"response"`
	Error    string `json:"error,omitempty"`
}

func (a *Adapter) askOllama(ctx context.Context, prompt string, cfg Config) (string, error) {
	baseURL := cfg.BaseURL
	if baseURL == "" {
		baseURL = "http://localhost:11434"
	}
	baseURL = strings.TrimRight(baseURL, "/")

	model := cfg.Model
	if model == "" {
		model = "llama3"
	}

	body := ollamaRequest{
		Model:  model,
		Prompt: prompt,
		Stream: false,
	}

	payload, err := json.Marshal(body)
	if err != nil {
		return "", fmt.Errorf("hermes ollama marshal: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/generate", bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("hermes ollama request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := a.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("hermes ollama: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("hermes ollama read: %w", err)
	}

	var result ollamaResponse
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", fmt.Errorf("hermes ollama decode: %w", err)
	}

	if result.Error != "" {
		return "", fmt.Errorf("hermes ollama: %s", result.Error)
	}

	return strings.TrimSpace(result.Response), nil
}

// ── Status ──

// Status returns a human-readable description of the adapter's state.
func (a *Adapter) Status() map[string]interface{} {
	a.mu.RLock()
	defer a.mu.RUnlock()

	if !a.config.Enabled() {
		return map[string]interface{}{
			"enabled":  false,
			"status":   "not configured",
			"provider": "",
		}
	}

	return map[string]interface{}{
		"enabled":  true,
		"status":   "ready",
		"provider": a.config.Provider,
		"model":    a.config.Model,
	}
}
