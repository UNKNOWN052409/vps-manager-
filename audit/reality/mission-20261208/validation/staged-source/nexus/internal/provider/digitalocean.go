package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
)

type digitalOcean struct {
	token   string
	baseURL string // override for testing; empty = use production API
}

func (d *digitalOcean) Name() string { return "digitalocean" }

func (d *digitalOcean) Revive(ctx context.Context, nodeID string) error {
	// DO tags droplets. We assume nodeID matches a droplet name or tag.
	// Try by name first, then tag.
	id, err := d.findDroplet(ctx, nodeID)
	if err != nil {
		// Try as tag
		droplets, err2 := d.findByTag(ctx, nodeID)
		if err2 != nil || len(droplets) == 0 {
			return fmt.Errorf("droplet not found: %v / %v", err, err2)
		}
		id = droplets[0]
	}
	return d.reboot(ctx, id)
}

type doDroplet struct {
	ID   int      `json:"id"`
	Name string   `json:"name"`
	Tags []string `json:"tags"`
}

type doListResp struct {
	Droplets []doDroplet `json:"droplets"`
}

func (d *digitalOcean) doReq(ctx context.Context, path string) (*http.Response, error) {
	base := d.baseURL
	if base == "" {
		base = "https://api.digitalocean.com/v2"
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", base+path, nil)
	req.Header.Set("Authorization", "Bearer "+d.token)
	return http.DefaultClient.Do(req)
}

func (d *digitalOcean) findDroplet(ctx context.Context, name string) (int, error) {
	resp, err := d.doReq(ctx, "/droplets?per_page=200")
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	var list doListResp
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return 0, err
	}
	for _, dr := range list.Droplets {
		if dr.Name == name {
			return dr.ID, nil
		}
	}
	return 0, fmt.Errorf("no droplet named %s", name)
}

func (d *digitalOcean) findByTag(ctx context.Context, tag string) ([]int, error) {
	resp, err := d.doReq(ctx, "/droplets?tag_name="+tag+"&per_page=200")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var list doListResp
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}
	var ids []int
	for _, dr := range list.Droplets {
		ids = append(ids, dr.ID)
	}
	return ids, nil
}

func (d *digitalOcean) reboot(ctx context.Context, dropletID int) error {
	base := d.baseURL
	if base == "" {
		base = "https://api.digitalocean.com/v2"
	}
	body := `{"type":"reboot"}`
	req, _ := http.NewRequestWithContext(ctx, "POST",
		fmt.Sprintf("%s/droplets/%d/actions", base, dropletID),
		strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+d.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("DO API: %s", resp.Status)
	}
	return nil
}

func (d *digitalOcean) Create(ctx context.Context, name, group string) error {
	base := d.baseURL
	if base == "" {
		base = "https://api.digitalocean.com/v2"
	}
	region := envOrDefault("DO_REGION", "nyc1")
	size := envOrDefault("DO_SIZE", "s-1vcpu-1gb")
	image := envOrDefault("DO_IMAGE", "ubuntu-22-04-x64")

	body := fmt.Sprintf(`{
		"name":"%s",
		"region":"%s",
		"size":"%s",
		"image":"%s",
		"tags":["%s"],
		"ssh_keys":[]
	}`, name, region, size, image, group)

	req, _ := http.NewRequestWithContext(ctx, "POST",
		base+"/droplets",
		strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+d.token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("DO create: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return fmt.Errorf("DO create API: %s", resp.Status)
	}
	slog.Info("DigitalOcean created droplet",
		"name", name, "region", region, "size", size, "image", image, "group", group)
	return nil
}
