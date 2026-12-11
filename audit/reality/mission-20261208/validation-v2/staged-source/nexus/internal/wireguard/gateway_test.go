package wireguard

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestGeneratePlan(t *testing.T) {
	plan, blockers, err := GeneratePlan(Request{NodeID: "cell-a", Endpoint: "203.0.113.10", ListenPort: 51821}, "")
	if err != nil {
		t.Fatalf("GeneratePlan error: %v", err)
	}
	if len(blockers) != 0 {
		t.Fatalf("blockers: %v", blockers)
	}
	for name, key := range map[string]string{"server_private": plan.ServerPrivate, "server_public": plan.ServerPublic, "client_private": plan.ClientPrivate, "client_public": plan.ClientPublic} {
		raw, err := base64.StdEncoding.DecodeString(key)
		if err != nil || len(raw) != 32 {
			t.Fatalf("%s is not a 32-byte base64 key: len=%d err=%v", name, len(raw), err)
		}
	}
	if !strings.Contains(plan.ClientConfig, "Endpoint = 203.0.113.10:51821") {
		t.Fatalf("client config missing endpoint: %s", plan.ClientConfig)
	}
	if !strings.Contains(plan.Script, "wg-quick up") || !strings.Contains(plan.Script, "iptables -t nat") {
		t.Fatalf("server script missing wg/nat setup: %s", plan.Script)
	}
}

func TestPreflightAndVerifyScriptsContainSafetyChecks(t *testing.T) {
	req := Normalize(Request{NodeID: "cell-a", ListenPort: 51820}, "203.0.113.10")
	pre := PreflightScript(req)
	for _, want := range []string{"requires Linux kernel", "requires root", "need wg", "udp_port_${PORT}"} {
		if !strings.Contains(pre, want) {
			t.Fatalf("preflight script missing %q:\n%s", want, pre)
		}
	}
	verify := VerifyScript(req)
	for _, want := range []string{"wg show", "ip_forward", "udp_listen"} {
		if !strings.Contains(verify, want) {
			t.Fatalf("verify script missing %q:\n%s", want, verify)
		}
	}
}

func TestValidateBlockers(t *testing.T) {
	req := Normalize(Request{}, "")
	blockers := Validate(req)
	if len(blockers) == 0 {
		t.Fatal("expected blockers for missing node/endpoint")
	}
}
