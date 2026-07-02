package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

type linode struct {
	token string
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
	ID   int    `json:"id"`
	Label string `json:"label"`
	Tags []string `json:"tags"`
}

type linodeListResp struct {
	Data []linodeInstance `json:"data"`
}

func (l *linode) doReq(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, _ := http.NewRequestWithContext(ctx, method, "https://api.linode.com/v4"+path, bytes.NewReader(body))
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
