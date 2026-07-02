package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

type vultrImpl struct {
	token string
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
	req, _ := http.NewRequestWithContext(ctx, method, "https://api.vultr.com/v2"+path, nil)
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
