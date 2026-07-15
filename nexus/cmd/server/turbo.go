// Package main — see main.go for server entry point.
package main

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/omega-vps/nexus/internal/fleet"
	"github.com/omega-vps/protocol"
)

func turboDownload(w http.ResponseWriter, r *http.Request, target string, manager *fleet.Manager, reg *fleet.ConnRegistry) {
	if target == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "url required"})
		return
	}
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "url must be http or https"})
		return
	}

	maxMB := int64(512)
	if raw := os.Getenv("FABRIC_TURBO_MAX_MB"); raw != "" {
		if v, err := strconv.ParseInt(raw, 10, 64); err == nil && v > 0 {
			maxMB = v
		}
	}

	headReq, _ := http.NewRequestWithContext(r.Context(), http.MethodHead, target, nil)
	headResp, err := http.DefaultClient.Do(headReq)
	if err != nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": "HEAD failed: " + err.Error()})
		return
	}
	defer headResp.Body.Close()
	if headResp.StatusCode >= 400 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadGateway)
		json.NewEncoder(w).Encode(map[string]string{"error": fmt.Sprintf("origin HEAD returned %s", headResp.Status)})
		return
	}
	size := headResp.ContentLength
	if size <= 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		json.NewEncoder(w).Encode(map[string]string{"error": "origin did not provide content-length; Turbo range mode cannot split it yet"})
		return
	}
	if size > maxMB*1024*1024 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		json.NewEncoder(w).Encode(map[string]interface{}{"error": "file exceeds FABRIC_TURBO_MAX_MB", "max_mb": maxMB, "size": size})
		return
	}

	nodes := make([]*fleet.Node, 0)
	for _, n := range manager.ListNodes() {
		if n.Status != fleet.StatusAlive && n.Status != fleet.StatusOverloaded {
			continue
		}
		if n.Offering.Type == fleet.OfferingBandwidth || n.Offering.Type == fleet.OfferingFull || n.Offering.Type == fleet.OfferingCPU || n.Offering.Type == "" {
			nodes = append(nodes, n)
		}
	}
	if len(nodes) == 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusServiceUnavailable)
		json.NewEncoder(w).Encode(map[string]string{"error": "no alive Cells available for Turbo download"})
		return
	}
	if int64(len(nodes)) > size {
		nodes = nodes[:int(size)]
	}

	type chunk struct {
		Index int
		Node  string
		Start int64
		End   int64
		Data  []byte
		Err   string
	}
	chunks := make([]chunk, len(nodes))
	chunkSize := size / int64(len(nodes))
	for i, n := range nodes {
		start := int64(i) * chunkSize
		end := start + chunkSize - 1
		if i == len(nodes)-1 {
			end = size - 1
		}
		chunks[i] = chunk{Index: i, Node: n.ID, Start: start, End: end}
	}

	var wg sync.WaitGroup
	for i := range chunks {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			c := &chunks[i]
			cmdText := fmt.Sprintf("curl -LfsS --range %d-%d %s | base64 | tr -d '\\n'", c.Start, c.End, shellQuote(target))
			cmd := protocol.Command{
				CmdID:  fmt.Sprintf("turbo-%s-%d-%d", c.Node, c.Index, time.Now().UnixNano()),
				Action: "exec",
				Params: map[string]string{"cmd": cmdText},
			}
			select {
			case result := <-reg.SendCommandMultiplexed(c.Node, cmd):
				if !result.Success {
					c.Err = result.Output
					return
				}
				data, err := base64.StdEncoding.DecodeString(strings.TrimSpace(result.Output))
				if err != nil {
					c.Err = "base64 decode: " + err.Error()
					return
				}
				want := c.End - c.Start + 1
				if int64(len(data)) != want {
					c.Err = fmt.Sprintf("range size mismatch: got %d want %d", len(data), want)
					return
				}
				c.Data = data
			case <-time.After(90 * time.Second):
				c.Err = "chunk timeout"
			case <-r.Context().Done():
				c.Err = r.Context().Err().Error()
			}
		}(i)
	}
	wg.Wait()
	for _, c := range chunks {
		if c.Err != "" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadGateway)
			json.NewEncoder(w).Encode(map[string]interface{}{"error": c.Err, "node": c.Node, "chunk": c.Index})
			return
		}
	}

	ctype := headResp.Header.Get("Content-Type")
	if ctype == "" {
		ctype = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ctype)
	w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	w.Header().Set("X-Fabric-Turbo-Nodes", strconv.Itoa(len(chunks)))
	w.WriteHeader(http.StatusOK)
	for _, c := range chunks {
		if _, err := w.Write(c.Data); err != nil {
			return
		}
	}
}
