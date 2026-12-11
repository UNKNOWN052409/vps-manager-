package handlers

import (
	"crypto/hmac"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestB64urlRoundTrip(t *testing.T) {
	tests := []struct {
		name string
		data []byte
	}{
		{"empty", []byte{}},
		{"single byte", []byte{0x00}},
		{"hello", []byte("hello world")},
		{"random 16 bytes", []byte{0x00, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f}},
		{"padding boundary 1 byte", []byte{0x61}},
		{"padding boundary 2 bytes", []byte{0x61, 0x62}},
		{"padding boundary 3 bytes", []byte{0x61, 0x62, 0x63}},
		{"all zeros 32 bytes", make([]byte, 32)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			enc := b64urlEncode(tt.data)
			if enc == "" && len(tt.data) > 0 {
				t.Fatal("encode returned empty string")
			}
			dec, err := b64urlDecode(enc)
			if err != nil {
				t.Fatalf("decode: %v", err)
			}
			if len(dec) != len(tt.data) {
				t.Fatalf("length mismatch: %d vs %d", len(dec), len(tt.data))
			}
			for i := range tt.data {
				if dec[i] != tt.data[i] {
					t.Fatalf("byte %d: %02x vs %02x", i, dec[i], tt.data[i])
				}
			}
		})
	}
}

func TestB64urlDecode_InvalidInput(t *testing.T) {
	_, err := b64urlDecode("!!!@@@")
	if err == nil {
		t.Error("expected error for invalid chars")
	}
}

func TestParseInvitePayload_Minimal(t *testing.T) {
	// Minimum required fields
	payload := "nexus=test1|uid=abc123"
	claim, err := parseInvitePayload(payload)
	if err != nil {
		t.Fatalf("parseInvitePayload: %v", err)
	}
	if claim.Nexus != "test1" {
		t.Errorf("Nexus = %q, want test1", claim.Nexus)
	}
	if claim.UID != "abc123" {
		t.Errorf("UID = %q, want abc123", claim.UID)
	}
	if claim.Group != "default" {
		t.Errorf("Group = %q, want default", claim.Group)
	}
	if claim.Role != "member" {
		t.Errorf("Role = %q, want member", claim.Role)
	}
}

func TestParseInvitePayload_Full(t *testing.T) {
	payload := "nexus=test2|group=admins|role=owner|expires=9999999999|uid=xyz789"
	claim, err := parseInvitePayload(payload)
	if err != nil {
		t.Fatalf("parseInvitePayload: %v", err)
	}
	if claim.Nexus != "test2" || claim.Group != "admins" || claim.Role != "owner" || claim.UID != "xyz789" || claim.Expires != 9999999999 {
		t.Errorf("unexpected claim: %+v", claim)
	}
}

func TestParseInvitePayload_MissingNexus(t *testing.T) {
	_, err := parseInvitePayload("uid=abc123")
	if err == nil {
		t.Error("expected error for missing nexus")
	}
}

func TestParseInvitePayload_MissingUID(t *testing.T) {
	_, err := parseInvitePayload("nexus=test1")
	if err == nil {
		t.Error("expected error for missing uid")
	}
}

func TestParseInvitePayload_Expired(t *testing.T) {
	payload := "nexus=test1|uid=abc123|expires=1"
	_, err := parseInvitePayload(payload)
	if err == nil {
		t.Error("expected error for expired invite")
	}
}

func TestParseInvitePayload_InvalidExpiry(t *testing.T) {
	payload := "nexus=test1|uid=abc123|expires=notanumber"
	_, err := parseInvitePayload(payload)
	if err == nil {
		t.Error("expected error for invalid expiry")
	}
}

func TestParseInvitePayload_LegacyToken(t *testing.T) {
	payload := "nexus=test1|uid=abc123|token=somelegacy"
	_, err := parseInvitePayload(payload)
	if err == nil {
		t.Error("expected error for legacy token-bearing invite")
	}
}

func TestParseInvitePayload_UnknownKeysIgnored(t *testing.T) {
	payload := "nexus=test3|uid=abc|unknown=whatever|foo=bar"
	claim, err := parseInvitePayload(payload)
	if err != nil {
		t.Fatalf("parseInvitePayload: %v", err)
	}
	if claim.Nexus != "test3" || claim.UID != "abc" {
		t.Errorf("unexpected claim: %+v", claim)
	}
}

func TestVerifyInviteHMAC_Valid(t *testing.T) {
	key := "test-signing-key"
	payload := "nexus=test1|uid=abc"
	mac := hmacSHA256(payload, key)
	sig := b64urlEncode(mac)
	if !verifyInviteHMAC(payload, sig, key) {
		t.Error("expected valid HMAC to verify")
	}
}

func TestVerifyInviteHMAC_WrongKey(t *testing.T) {
	payload := "nexus=test1|uid=abc"
	mac := hmacSHA256(payload, "key1")
	sig := b64urlEncode(mac)
	if verifyInviteHMAC(payload, sig, "key2") {
		t.Error("expected verification to fail with wrong key")
	}
}

func TestVerifyInviteHMAC_BadSignature(t *testing.T) {
	if verifyInviteHMAC("payload", "not-valid-base64url", "key") {
		t.Error("expected verification to fail with bad signature")
	}
}

func TestVerifyInviteHMAC_ShortSignature(t *testing.T) {
	// 16 bytes instead of 32
	shortSig := b64urlEncode([]byte("0123456789abcdef"))
	if verifyInviteHMAC("payload", shortSig, "key") {
		t.Error("expected verification to fail with short signature")
	}
}

func TestMintAndVerifyInvite_RoundTrip(t *testing.T) {
	key := "test-signing-key-mint"
	code, err := mintInvite("my-nexus", "my-group", "my-role", key, 24*time.Hour)
	if err != nil {
		t.Fatalf("mintInvite: %v", err)
	}
	if code == "" {
		t.Fatal("expected non-empty invite code")
	}
	if len(code) < 10 {
		t.Fatalf("invite code too short: %s", code)
	}

	claim, err := verifyInviteCode(code, key)
	if err != nil {
		t.Fatalf("verifyInviteCode: %v", err)
	}
	if claim.Nexus != "my-nexus" || claim.Group != "my-group" || claim.Role != "my-role" {
		t.Errorf("unexpected claim: %+v", claim)
	}
	if claim.UID == "" {
		t.Error("expected non-empty UID")
	}
	if claim.Expires == 0 {
		t.Error("expected non-zero expiry")
	}
}

func TestMintInvite_NoSigningKey(t *testing.T) {
	_, err := mintInvite("n", "g", "r", "", time.Hour)
	if err == nil {
		t.Error("expected error with empty signing key")
	}
}

func TestVerifyInviteCode_InvalidFormat(t *testing.T) {
	tests := []struct {
		name string
		code string
	}{
		{"empty", ""},
		{"wrong prefix", "xxx1.payload.sig"},
		{"single part", "ovps1"},
		{"two parts", "ovps1.payload"},
		{"four parts", "ovps1.a.b.c"},
		{"empty payload", "ovps1..sig"},
		{"trailing dot", "ovps1.payload."},
		{"contains shell chars", "ovps1.pay'load.sig"},
		{"contains spaces", "ovps1.pay load.sig"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := verifyInviteCode(tt.code, "key")
			if err == nil {
				t.Error("expected error for invalid format")
			}
		})
	}
}

func TestVerifyInviteCode_NoSigningKey(t *testing.T) {
	_, err := verifyInviteCode("ovps1.payload.sig", "")
	if err == nil {
		t.Error("expected error with empty signing key")
	}
}

func TestVerifyInviteCode_WrongKey(t *testing.T) {
	code, err := mintInvite("n", "g", "r", "correct-key", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	_, err = verifyInviteCode(code, "wrong-key")
	if err == nil {
		t.Error("expected error with wrong signing key")
	}
}

func TestVerifyInviteCode_BadEncoding(t *testing.T) {
	_, err := verifyInviteCode("ovps1.not-valid-base64url.sig", "key")
	if err == nil {
		t.Error("expected error for bad encoding")
	}
}

func TestMarkInviteUsed_FirstUse(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "used.json")
	uid := "test-uid-1"

	err := markInviteUsed(path, uid)
	if err != nil {
		t.Fatalf("markInviteUsed: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) == 0 {
		t.Fatal("expected non-empty file")
	}
}

func TestMarkInviteUsed_Duplicate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "used.json")
	uid := "test-uid-dup"

	err := markInviteUsed(path, uid)
	if err != nil {
		t.Fatalf("first markInviteUsed: %v", err)
	}
	err = markInviteUsed(path, uid)
	if err == nil {
		t.Error("expected error for duplicate usage")
	}
}

func TestMarkInviteUsed_EmptyUID(t *testing.T) {
	err := markInviteUsed(t.TempDir()+"/used.json", "")
	if err == nil {
		t.Error("expected error for empty uid")
	}
}

func TestLoadUsedInvites_FileNotFound(t *testing.T) {
	// Should not panic or error
	loadUsedInvites("/nonexistent/path.json")
	// Verify usedInvites map is still accessible
	usedMu.Lock()
	defer usedMu.Unlock()
	if usedInvites == nil {
		t.Error("usedInvites should never be nil")
	}
}

func TestMarkThenLoadUsedInvites(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "used.json")

	// Clear the global map first
	usedMu.Lock()
	usedInvites = make(map[string]int64)
	usedMu.Unlock()

	err := markInviteUsed(path, "uid-save-load")
	if err != nil {
		t.Fatal(err)
	}

	// Reload from file
	loadUsedInvites(path)

	usedMu.Lock()
	_, exists := usedInvites["uid-save-load"]
	usedMu.Unlock()
	if !exists {
		t.Error("expected uid-save-load to exist in usedInvites after reload")
	}
}

func TestLoadUsedInvites_EmptyFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "empty.json")
	os.WriteFile(path, []byte{}, 0600)

	// Should not panic
	loadUsedInvites(path)
}

func TestLoadUsedInvites_InvalidJSON(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bad.json")
	os.WriteFile(path, []byte("{invalid json"), 0600)

	// Should warn but not panic
	loadUsedInvites(path)
}

// hmacSHA256 computes HMAC-SHA256 for testing without importing crypto/hmac.
func hmacSHA256(payload, key string) []byte {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(payload))
	return mac.Sum(nil)
}

func split3(s, sep string) [3]string {
	var out [3]string
	for i := 0; i < 2 && len(s) > 0; i++ {
		idx := indexOf(s, sep)
		if idx < 0 {
			break
		}
		out[i] = s[:idx]
		s = s[idx+len(sep):]
	}
	out[2] = s
	return out
}

func indexOf(s, sep string) int {
	for i := 0; i <= len(s)-len(sep); i++ {
		if s[i:i+len(sep)] == sep {
			return i
		}
	}
	return -1
}
