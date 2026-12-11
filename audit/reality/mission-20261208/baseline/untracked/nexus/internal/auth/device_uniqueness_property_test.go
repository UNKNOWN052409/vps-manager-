package auth

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"
)

func newDeviceUniquenessFixture(t *testing.T, path string) *Authenticator {
	t.Helper()
	a, err := NewAuthenticator(path, "device-uniqueness-fixture")
	if err != nil {
		t.Fatal("open isolated auth fixture:", err)
	}
	a.db.SetMaxOpenConns(4)
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func issueDeviceUniquenessFixture(t *testing.T, a *Authenticator, uid, group, role string) string {
	t.Helper()
	token, err := a.IssueDeviceCredential(uid, group, role)
	if err != nil {
		t.Fatal("issue isolated device credential:", err)
	}
	return token
}

// Exercise many credentials targeting one node, with both same-group and
// cross-group claims. Use only existing public auth APIs for old-source replay.
func TestDeviceCredentialUniqueActiveNodeOwnershipProperty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ownership.db")
	a := newDeviceUniquenessFixture(t, path)
	type binding struct{ token, node, group string }
	var retained []binding
	roles := []string{RoleGuest, RoleMember, RoleAdmin}
	for wave := 0; wave < 12; wave++ {
		n := 2 + wave%5
		tokens, groups := make([]string, n), make([]string, n)
		node := fmt.Sprintf("shared-node-%d", wave)
		for i := range tokens {
			groups[i] = "default"
			if wave%2 == 1 {
				groups[i] = fmt.Sprintf("group-%d", i%3)
			}
			tokens[i] = issueDeviceUniquenessFixture(t, a, fmt.Sprintf("unique-%d-%d", wave, i), groups[i], roles[i%len(roles)])
		}
		winner := wave % n
		if !a.AuthorizeDevice(tokens[winner], node, groups[winner], true) {
			t.Fatalf("wave %d: initial owner rejected", wave)
		}
		for offset := 1; offset < n; offset++ {
			i := (winner + offset) % n
			if a.AuthorizeDevice(tokens[i], node, groups[i], true) {
				t.Fatalf("wave %d: a second credential claimed an active node", wave)
			}
			if a.AuthorizeDevice(tokens[i], node, "", false) {
				t.Fatalf("wave %d: rejected credential authorized node access", wave)
			}
			stored, group, ok := a.DeviceIdentity(tokens[i])
			if !ok || stored != "" || group != groups[i] {
				t.Fatalf("wave %d: rejected claim damaged unbound enrollment", wave)
			}
		}
		if !a.AuthorizeDevice(tokens[winner], node, groups[winner], true) || !a.AuthorizeDevice(tokens[winner], node, "", false) {
			t.Fatalf("wave %d: unique owner lost idempotent access", wave)
		}
		if a.AuthorizeDevice(tokens[winner], node+"-other", groups[winner], true) || a.AuthorizeDevice(tokens[winner], node, "wrong-group", false) {
			t.Fatalf("wave %d: original scope restriction weakened", wave)
		}
		var count int
		if err := a.db.QueryRow("SELECT COUNT(*) FROM device_credentials WHERE node_id=? AND revoked=0", node).Scan(&count); err != nil || count != 1 {
			t.Fatalf("wave %d: persisted owner count=%d error=%v", wave, count, err)
		}
		retained = append(retained, binding{tokens[winner], node, groups[winner]})
	}
	if err := a.Close(); err != nil {
		t.Fatal("close isolated fixture:", err)
	}
	a = newDeviceUniquenessFixture(t, path)
	for i, owner := range retained {
		stored, group, ok := a.DeviceIdentity(owner.token)
		if !ok || stored != owner.node || group != owner.group || !a.AuthorizeDevice(owner.token, owner.node, owner.group, false) {
			t.Fatalf("binding %d: reopen lost unique owner", i)
		}
	}
}

func TestDeviceCredentialConcurrentNodeOwnershipProperty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "concurrent.db")
	// Independent database handles prevent an in-process Authenticator mutex from
	// disguising a missing database ownership predicate.
	first := newDeviceUniquenessFixture(t, path)
	second := newDeviceUniquenessFixture(t, path)
	for wave := 0; wave < 8; wave++ {
		const contenders = 8
		tokens, groups := make([]string, contenders), make([]string, contenders)
		node := fmt.Sprintf("concurrent-node-%d", wave)
		for i := range tokens {
			groups[i] = fmt.Sprintf("group-%d", (wave+i)%3)
			tokens[i] = issueDeviceUniquenessFixture(t, first, fmt.Sprintf("concurrent-%d-%d", wave, i), groups[i], RoleMember)
		}
		type outcome struct {
			index    int
			accepted bool
		}
		results := make(chan outcome, contenders)
		start := make(chan struct{})
		for i := range tokens {
			go func(index int) {
				<-start
				a := first
				if index%2 == 1 {
					a = second
				}
				results <- outcome{index, a.AuthorizeDevice(tokens[index], node, groups[index], true)}
			}(i)
		}
		close(start)
		timer := time.NewTimer(2 * time.Second)
		successes, winner := 0, -1
		for range tokens {
			select {
			case result := <-results:
				if result.accepted {
					successes++
					winner = result.index
				}
			case <-timer.C:
				t.Fatalf("wave %d: concurrent claims did not finish within watchdog", wave)
			}
		}
		timer.Stop()
		if successes != 1 {
			t.Fatalf("wave %d: expected one owner, accepted %d", wave, successes)
		}
		var owners int
		if err := first.db.QueryRow("SELECT COUNT(*) FROM device_credentials WHERE node_id=? AND revoked=0", node).Scan(&owners); err != nil || owners != 1 {
			t.Fatalf("wave %d: persisted owners=%d error=%v", wave, owners, err)
		}
		for _, a := range []*Authenticator{first, second} {
			if !a.AuthorizeDevice(tokens[winner], node, groups[winner], false) {
				t.Fatalf("wave %d: committed owner is not visible to both handles", wave)
			}
		}
	}
}

func TestDeviceCredentialLegacyAmbiguityFailsClosedProperty(t *testing.T) {
	a := newDeviceUniquenessFixture(t, filepath.Join(t.TempDir(), "legacy.db"))
	for wave := 0; wave < 4; wave++ {
		n := 2 + wave
		node := fmt.Sprintf("legacy-duplicate-%d", wave)
		tokens := make([]string, n)
		for i := range tokens {
			uid := fmt.Sprintf("legacy-%d-%d", wave, i)
			tokens[i] = issueDeviceUniquenessFixture(t, a, uid, "default", RoleMember)
			// Reproduce persisted pre-fix duplicates, without relying on a new helper.
			if _, err := a.db.Exec("UPDATE device_credentials SET node_id=? WHERE invite_uid=?", node, uid); err != nil {
				t.Fatal("seed legacy ownership:", err)
			}
		}
		outsider := issueDeviceUniquenessFixture(t, a, fmt.Sprintf("outsider-%d", wave), "other-group", RoleGuest)
		for i, token := range tokens {
			stored, group, ok := a.DeviceIdentity(token)
			if ok || stored != "" || group != "" {
				t.Fatalf("wave %d owner %d: ambiguous identity accepted", wave, i)
			}
			if a.AuthorizeDevice(token, node, "default", true) || a.AuthorizeDevice(token, node, "", false) || a.AuthorizeDevice(token, node+"-other", "default", true) {
				t.Fatalf("wave %d owner %d: ambiguous binding authorized", wave, i)
			}
		}
		if a.AuthorizeDevice(outsider, node, "other-group", true) {
			t.Fatalf("wave %d: outsider claimed ambiguous node", wave)
		}
		stored, group, ok := a.DeviceIdentity(outsider)
		if !ok || stored != "" || group != "other-group" {
			t.Fatalf("wave %d: failed claim damaged outsider credential", wave)
		}
		var rows, active int
		if err := a.db.QueryRow("SELECT COUNT(*), COALESCE(SUM(CASE WHEN revoked=0 THEN 1 ELSE 0 END),0) FROM device_credentials WHERE node_id=?", node).Scan(&rows, &active); err != nil || rows != n || active != n {
			t.Fatalf("wave %d: legacy rows changed: rows=%d active=%d error=%v", wave, rows, active, err)
		}
	}
}

func TestDeviceCredentialRevokedNodeOwnershipProperty(t *testing.T) {
	a := newDeviceUniquenessFixture(t, filepath.Join(t.TempDir(), "revoked.db"))
	old := issueDeviceUniquenessFixture(t, a, "revoked-owner", "old-group", RoleMember)
	current := issueDeviceUniquenessFixture(t, a, "new-owner", "new-group", RoleMember)
	third := issueDeviceUniquenessFixture(t, a, "third-owner", "third-group", RoleGuest)
	if !a.AuthorizeDevice(old, "reclaimed-node", "old-group", true) {
		t.Fatal("initial owner rejected")
	}
	// Revocation is explicit fixture setup, never a side effect of authorization.
	if _, err := a.db.Exec("UPDATE device_credentials SET revoked=1 WHERE invite_uid=?", "revoked-owner"); err != nil {
		t.Fatal("seed revoked owner:", err)
	}
	if _, _, ok := a.DeviceIdentity(old); ok || a.AuthorizeDevice(old, "reclaimed-node", "old-group", true) {
		t.Fatal("revoked credential accepted")
	}
	if !a.AuthorizeDevice(current, "reclaimed-node", "new-group", true) {
		t.Fatal("revoked history blocked a new unique active owner")
	}
	if a.AuthorizeDevice(third, "reclaimed-node", "third-group", true) {
		t.Fatal("third credential displaced current owner")
	}
	var node string
	var revoked, rows int
	if err := a.db.QueryRow("SELECT node_id, revoked FROM device_credentials WHERE invite_uid=?", "revoked-owner").Scan(&node, &revoked); err != nil || node != "reclaimed-node" || revoked != 1 {
		t.Fatal("historical revoked binding was changed")
	}
	if err := a.db.QueryRow("SELECT COUNT(*) FROM device_credentials").Scan(&rows); err != nil || rows != 3 {
		t.Fatal("authorization removed persisted credentials")
	}
}
