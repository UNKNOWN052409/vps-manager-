package handlers

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	usedMu      sync.Mutex
	usedInvites = make(map[string]int64)
)

type inviteClaim struct {
	Nexus   string
	Group   string
	Role    string
	Expires int64
	UID     string
}

func b64urlDecode(s string) ([]byte, error) {
	pad := (4 - len(s)%4) % 4
	for i := 0; i < pad; i++ {
		s += "="
	}
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	return base64.StdEncoding.DecodeString(s)
}

func b64urlEncode(data []byte) string {
	s := base64.StdEncoding.EncodeToString(data)
	s = strings.ReplaceAll(s, "+", "-")
	s = strings.ReplaceAll(s, "/", "_")
	s = strings.TrimRight(s, "=")
	return s
}

func verifyInviteHMAC(payload, sigB64, key string) bool {
	sigBytes, err := b64urlDecode(sigB64)
	if err != nil || len(sigBytes) != 32 {
		return false
	}
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(payload))
	expected := mac.Sum(nil)
	return hmac.Equal(sigBytes, expected)
}

func parseInvitePayload(payload string) (inviteClaim, error) {
	var claim inviteClaim
	claim.Group = "default"
	claim.Role = "member"
	for _, kv := range strings.Split(payload, "|") {
		parts := strings.SplitN(kv, "=", 2)
		if len(parts) != 2 {
			continue
		}
		key, val := parts[0], parts[1]
		switch key {
		case "nexus":
			claim.Nexus = val
		case "group":
			claim.Group = val
		case "role":
			claim.Role = val
		case "expires":
			exp, err := strconv.ParseInt(val, 10, 64)
			if err != nil {
				return claim, fmt.Errorf("invalid invite expiry")
			}
			claim.Expires = exp
		case "uid":
			claim.UID = val
		case "token":
			return claim, fmt.Errorf("legacy token-bearing invite rejected")
		}
	}
	if claim.Nexus == "" || claim.UID == "" {
		return claim, fmt.Errorf("invite missing nexus or uid")
	}
	if claim.Expires > 0 && time.Now().Unix() > claim.Expires {
		return claim, fmt.Errorf("invite expired")
	}
	return claim, nil
}

func verifyInviteCode(invite, signingKey string) (inviteClaim, error) {
	if signingKey == "" {
		return inviteClaim{}, fmt.Errorf("invite signing key not configured")
	}
			if invite == "" || strings.ContainsAny(invite, " '\"`$\\\n\r\t") {
		return inviteClaim{}, fmt.Errorf("invalid invite")
	}
	parts := strings.Split(invite, ".")
	if len(parts) != 3 || parts[0] != "ovps1" || parts[1] == "" || parts[2] == "" {
		return inviteClaim{}, fmt.Errorf("invalid invite format")
	}
	decodedPayload, err := b64urlDecode(parts[1])
	if err != nil {
		return inviteClaim{}, fmt.Errorf("invalid invite encoding")
	}
	payload := string(decodedPayload)
	if !verifyInviteHMAC(payload, parts[2], signingKey) {
		return inviteClaim{}, fmt.Errorf("invalid invite signature")
	}
	return parseInvitePayload(payload)
}

func loadUsedInvites(path string) {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return
	}
	var loaded map[string]int64
	if err := json.Unmarshal(data, &loaded); err != nil {
		slog.Warn("Used-invite store ignored", "err", err)
		return
	}
	usedMu.Lock()
	for uid, ts := range loaded {
		usedInvites[uid] = ts
	}
	usedMu.Unlock()
	slog.Info("Loaded redeemed invites", "count", len(loaded))
}

func markInviteUsed(path, uid string) error {
	if uid == "" {
		return fmt.Errorf("invite missing uid")
	}
	usedMu.Lock()
	defer usedMu.Unlock()
	if usedInvites[uid] != 0 {
		return fmt.Errorf("invite already used")
	}
	usedInvites[uid] = time.Now().Unix()
	data, err := json.MarshalIndent(usedInvites, "", "  ")
	if err != nil {
		delete(usedInvites, uid)
		return err
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		delete(usedInvites, uid)
		return err
	}
	return nil
}

func mintInvite(nexus, group, role, signingKey string, ttl time.Duration) (string, error) {
	if signingKey == "" {
		return "", fmt.Errorf("invite signing key missing")
	}
	raw := make([]byte, 16)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	expires := time.Now().Add(ttl).Unix()
	payload := fmt.Sprintf("nexus=%s|group=%s|role=%s|expires=%d|uid=%s", nexus, group, role, expires, b64urlEncode(raw))
	mac := hmac.New(sha256.New, []byte(signingKey))
	mac.Write([]byte(payload))
	signature := b64urlEncode(mac.Sum(nil))
	return fmt.Sprintf("ovps1.%s.%s", b64urlEncode([]byte(payload)), signature), nil
}
