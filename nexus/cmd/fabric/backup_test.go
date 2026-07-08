package main

import "testing"

func TestParseBackupRequestRequiresTarget(t *testing.T) {
	_, err := parseBackupRequest(nil)
	if err == nil {
		t.Fatalf("expected missing target error")
	}
}

func TestParseBackupRequestTargetAndScope(t *testing.T) {
	body, err := parseBackupRequest([]string{"./data", "--scope", "global"})
	if err != nil {
		t.Fatalf("parseBackupRequest: %v", err)
	}
	if body["target"] != "./data" {
		t.Fatalf("target = %v", body["target"])
	}
	if body["scope"] != "global" {
		t.Fatalf("scope = %v", body["scope"])
	}
}

func TestParseBackupRequestAllDefaultsToCurrentDirectory(t *testing.T) {
	body, err := parseBackupRequest([]string{"--all"})
	if err != nil {
		t.Fatalf("parseBackupRequest: %v", err)
	}
	if body["scope"] != "all" || body["target"] != "." {
		t.Fatalf("body = %#v", body)
	}
}
