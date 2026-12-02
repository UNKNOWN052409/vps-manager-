package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
)

type linode struct {
	token   string
	baseURL string // override for testing; empty = use production API
}

func (l *linode) Name() string { return "linode" }

func (l *linode) Revive(ctx context.Context, nodeID string) error {
	id, err := l.findLinode(ctx, nodeID)
	if err != nil {
		return err
	}
	return l.reboot(ctx, id)
}

type linodeInstance struct {
	ID    int      `json:"id"`
	Label string   `json:"label"`
	Tags  []string `json:"tags"`
}

type linodeListResp struct {
	Data []linodeInstance `json:"data"`
}

func (l *linode) doReq(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	base := l.baseURL
	if base == "" {
		base = "https://api.linode.com/v4"
	}
	req, _ := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+l.token)
	req.Header.Set("Content-Type", "application/json")
	return http.DefaultClient.Do(req)
}

func (l *linode) findLinode(ctx context.Context, label string) (int, error) {
	resp, err := l.doReq(ctx, "GET", "/linode/instances?page_size=500", nil)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	var list linodeListResp
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return 0, err
	}
	for _, inst := range list.Data {
		if inst.Label == label {
			return inst.ID, nil
		}
	}
	return 0, fmt.Errorf("no linode named %s", label)
}

func (l *linode) reboot(ctx context.Context, linodeID int) error {
	resp, err := l.doReq(ctx, "POST", fmt.Sprintf("/linode/instances/%d/reboot", linodeID), nil)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode >= 400 {
		return fmt.Errorf("Linode API: %s", resp.Status)
	}
	return nil
}

func (l *linode) Create(ctx context.Context, name, group string) error {
	region := envOrDefault("LINODE_REGION", "us-east")
	size := envOrDefault("LINODE_SIZE", "g6-nanode-1")
	image := envOrDefault("LINODE_IMAGE", "linode/ubuntu22.04")

	body := map[string]interface{}{
		"label":  name,
		"region": region,
		"type":   size,
		"image":  image,
		"tags":   []string{group},
	}
	bodyJSON, _ := json.Marshal(body)

	resp, err := l.doReq(ctx, "POST", "/linode/instances", bodyJSON)
	if err != nil {
		return fmt.Errorf("Linode create: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("Linode create API: %s", resp.Status)
	}
	slog.Info("Linode created instance",
		"name", name, "region", region, "size", size, "image", image, "group", group)
	return nil
}
