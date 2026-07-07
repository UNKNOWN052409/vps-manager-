package main

import (
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestDoTurboFetchRange(t *testing.T) {
	payload := []byte("abcdefghijklmnopqrstuvwxyz")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Range") != "bytes=5-9" {
			t.Fatalf("range header=%q", r.Header.Get("Range"))
		}
		w.WriteHeader(http.StatusPartialContent)
		_, _ = w.Write(payload[5:10])
	}))
	defer srv.Close()

	e := &Executor{}
	res := e.doTurboFetch(map[string]string{
		"url":   srv.URL,
		"start": "5",
		"end":   "9",
	})
	if !res.Success {
		t.Fatalf("turbo_fetch failed: %s", res.Output)
	}
	data, err := base64.StdEncoding.DecodeString(res.Output)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if string(data) != "fghij" {
		t.Fatalf("data=%q want fghij", string(data))
	}
}

func TestTrustedExecEnvAllowsAllCommands(t *testing.T) {
	t.Setenv("FABRIC_TRUSTED_EXEC", "1")
	t.Setenv("SENTRY_EXEC_WHITELIST", "")
	if got := parseSentryExecWhitelist(); got != nil {
		t.Fatalf("FABRIC_TRUSTED_EXEC=1 should allow all commands, got %v", got)
	}
}

func TestDoTurboFetchRejectsLargeChunk(t *testing.T) {
	e := &Executor{}
	res := e.doTurboFetch(map[string]string{
		"url":   "https://example.com/file.bin",
		"start": "0",
		"end":   fmt.Sprint(65 * 1024 * 1024),
	})
	if res.Success {
		t.Fatal("large range should fail")
	}
}
