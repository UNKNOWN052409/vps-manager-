package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// LightningReviver revives Lightning Studio instances.
// This implements the provider.Reviver interface so it can be used
// by the AutoReviver and the healing engine.
type LightningReviver struct {
	apiKey    string
	projectID string
	studioID  string
	client    *http.Client
}

func NewLightningReviver() *LightningReviver {
	return &LightningReviver{
		apiKey:    envOr("LIGHTNING_API_KEY", "1a783093-c553-43d9-bb10-a69246621e87"),
		projectID: envOr("LIGHTNING_PROJECT_ID", "01kxkmaz9njsbdgnxpncjpybdq"),
		studioID:  envOr("LIGHTNING_STUDIO_ID", "01kxngd599cvf5etcz0ap6m26k"),
		client:    &http.Client{Timeout: 60 * time.Second},
	}
}

func (l *LightningReviver) Name() string {
	return "lightning"
}

// Revive starts the Lightning Studio instance.
// It implements the provider.Reviver interface.
// nodeID is ignored — Lightning uses the configured studioID.
func (l *LightningReviver) Revive(ctx context.Context, nodeID string) error {
	url := fmt.Sprintf("https://lightning.ai/api/v1/projects/%s/cloudspaces/%s/instance/start",
		l.projectID, l.studioID)

	req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader("{}"))
	if err != nil {
		return fmt.Errorf("request: %w", err)
	}
	req.Header.Set("Authorization", l.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := l.client.Do(req)
	if err != nil {
		return fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 && resp.StatusCode != 202 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("lightning api %d: %s", resp.StatusCode, string(body))
	}

	return nil
}

// GetStudioIP returns the current public IP of the Studio instance.
func (l *LightningReviver) GetStudioIP() (string, error) {
	url := fmt.Sprintf("https://lightning.ai/api/v1/projects/%s/cloudspaces/%s/instance/status",
		l.projectID, l.studioID)

	req, _ := http.NewRequest("GET", url, nil)
	req.Header.Set("Authorization", l.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := l.client.Do(req)
	if err != nil {
		return "", fmt.Errorf("http: %w", err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	var result struct {
		InUse *struct {
			Phase    string `json:"phase"`
			PublicIP string `json:"public_ip_address"`
		} `json:"in_use"`
	}
	if err := json.Unmarshal(body, &result); err != nil {
		return "", fmt.Errorf("parse: %w", err)
	}
	if result.InUse == nil {
		return "", fmt.Errorf("no instance")
	}
	if result.InUse.Phase != "CLOUD_SPACE_INSTANCE_STATE_RUNNING" {
		return "", fmt.Errorf("not running (phase: %s)", result.InUse.Phase)
	}
	return result.InUse.PublicIP, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
