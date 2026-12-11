package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
)

type vultrImpl struct {
	token   string
	baseURL string // override base URL (for tests)
}

func (v *vultrImpl) Name() string { return "vultr" }

func (v *vultrImpl) Revive(ctx context.Context, nodeID string) error {
	id, err := v.findInstance(ctx, nodeID)
	if err != nil {
		return err
	}
	return v.reboot(ctx, id)
}

type vultrInstance struct {
	ID    string   `json:"id"`
	Label string   `json:"label"`
	Tags  []string `json:"tags"`
}

type vultrListResp struct {
	Instances []vultrInstance `json:"instances"`
}

func (v *vultrImpl) doReq(ctx context.Context, method, path string) (*http.Response, error) {
	base := v.baseURL
	if base == "" {
		base = "https://api.vultr.com/v2"
	}
	req, _ := http.NewRequestWithContext(ctx, method, base+path, nil)
	req.Header.Set("Authorization", "Bearer "+v.token)
	return http.DefaultClient.Do(req)
}

func (v *vultrImpl) findInstance(ctx context.Context, label string) (string, error) {
	resp, err := v.doReq(ctx, "GET", "/instances?per_page=500")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	var list vultrListResp
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return "", err
	}
	for _, inst := range list.Instances {
		if inst.Label == label {
			return inst.ID, nil
		}
	}
	return "", fmt.Errorf("no Vultr instance named %s", label)
}

func (v *vultrImpl) reboot(ctx context.Context, instanceID string) error {
	resp, err := v.doReq(ctx, "POST", "/instances/"+instanceID+"/reboot")
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Vultr API: %s", resp.Status)
	}
	return nil
}

func (v *vultrImpl) Create(ctx context.Context, name, group string) error {
	region := envOrDefault("VULTR_REGION", "ewr")
	plan := envOrDefault("VULTR_PLAN", "vc2-1c-1gb")
	image := envOrDefault("VULTR_IMAGE", "ubuntu-22-04-x64")

	body := map[string]interface{}{
		"label":    name,
		"region":   region,
		"plan":     plan,
		"image_id": image,
		"tags":     []string{group},
	}
	bodyJSON, _ := json.Marshal(body)

	base := v.baseURL
	if base == "" {
		base = "https://api.vultr.com/v2"
	}
	req, _ := http.NewRequestWithContext(ctx, "POST",
		base+"/instances",
		bytes.NewReader(bodyJSON))
	req.Header.Set("Authorization", "Bearer "+v.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("Vultr create: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("Vultr create API: %s", resp.Status)
	}
	slog.Info("Vultr created instance",
		"name", name, "region", region, "plan", plan, "image", image, "group", group)
	return nil
}
