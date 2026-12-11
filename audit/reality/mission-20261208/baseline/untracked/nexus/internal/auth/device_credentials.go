package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
)

func deviceCredentialHash(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

// IssueDeviceCredential creates an enrollment credential with no API/admin role.
// Only the digest is persisted. Existing shared-bearer registrations are retained.
func (a *Authenticator) IssueDeviceCredential(uid, group, role string) (string, error) {
	if uid == "" {
		return "", fmt.Errorf("invite uid required")
	}
	if group == "" {
		group = "default"
	}
	if role != RoleAdmin && role != RoleMember && role != RoleGuest {
		return "", fmt.Errorf("invalid enrollment role")
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	_, err := a.db.Exec("INSERT INTO device_credentials (credential_hash, invite_uid, group_name, role) VALUES (?, ?, ?, ?)", deviceCredentialHash(token), uid, group, role)
	if err != nil {
		return "", fmt.Errorf("persist device credential: %w", err)
	}
	return token, nil
}

// DeviceIdentity rejects ambiguous active node ownership without changing stored
// credentials. Unbound credentials remain valid for their initial enrollment.
func (a *Authenticator) DeviceIdentity(token string) (nodeID, group string, ok bool) {
	if token == "" {
		return "", "", false
	}
	err := a.db.QueryRow(`SELECT credential.node_id, credential.group_name
  FROM device_credentials AS credential
  WHERE credential.credential_hash=? AND credential.revoked=0
   AND (credential.node_id='' OR NOT EXISTS (
    SELECT 1 FROM device_credentials AS owner
    WHERE owner.node_id=credential.node_id AND owner.revoked=0
     AND owner.credential_hash<>credential.credential_hash
   ))`, deviceCredentialHash(token)).Scan(&nodeID, &group)
	if err != nil {
		return "", "", false
	}
	return nodeID, group, true
}

// AuthorizeDevice binds the first heartbeat atomically; poll/results require an
// existing binding. A browser session is never a device credential.
func (a *Authenticator) AuthorizeDevice(token, nodeID, group string, bind bool) bool {
	if token == "" || nodeID == "" {
		return false
	}
	if bind {
		if group == "" {
			group = "default"
		}
		// One SQLite write statement serializes competing claims across connections.
		// Exclude this credential so an existing unique binding stays idempotent;
		// active legacy duplicates reject every claimant without deleting any rows.
		hash := deviceCredentialHash(token)
		result, err := a.db.Exec(`UPDATE device_credentials SET node_id=?
   WHERE credential_hash=? AND revoked=0 AND group_name=?
    AND (node_id='' OR node_id=?)
    AND NOT EXISTS (
     SELECT 1 FROM device_credentials AS owner
     WHERE owner.node_id=? AND owner.revoked=0 AND owner.credential_hash<>?
    )`, nodeID, hash, group, nodeID, nodeID, hash)
		if err != nil {
			return false
		}
		n, err := result.RowsAffected()
		return err == nil && n == 1
	}
	stored, storedGroup, ok := a.DeviceIdentity(token)
	return ok && stored == nodeID && (group == "" || group == storedGroup)
}
