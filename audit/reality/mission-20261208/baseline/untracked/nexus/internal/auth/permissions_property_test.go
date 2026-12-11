package auth

import (
	"fmt"
	"math/rand"
	"strings"
	"testing"
)

// TestPropertyPermissionMapFailClosed generates raw permission maps at the
// untrusted-input boundary. Only known keys containing literal bool true may
// grant access. This does not assert that trusted Grant calls reject unknown keys.
func TestPropertyPermissionMapFailClosed(t *testing.T) {
	known := append([]string(nil), AllPermissions...)
	if len(known) != 7 {
		t.Fatalf("update the bounded generator for %d permissions; expected 7", len(known))
	}
	for _, raw := range []map[string]interface{}{nil, {}} {
		ps := PermissionSetFromMap(raw)
		for _, key := range known {
			if ps.Has(key) {
				t.Fatalf("empty input granted %q", key)
			}
		}
	}

	// Every boolean grant mask is visited, then one field is replaced by each
	// malformed type. Seeded omissions and unknown names vary the surrounding map.
	malformed := []interface{}{
		nil, "true", "false", "", 1, 0, float64(1),
		[]string{"true"}, map[string]bool{"allow": true},
	}
	for _, seed := range []int64{1, 7, 42, 20261207} {
		t.Run(fmt.Sprintf("seed_%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewSource(seed))
			for mask := 0; mask < 1<<uint(len(known)); mask++ {
				for mode := 0; mode <= len(malformed); mode++ {
					raw := make(map[string]interface{})
					want := make(map[string]bool)
					for bit, key := range known {
						want[key] = mask&(1<<uint(bit)) != 0
						raw[key] = want[key]
					}
					if mode > 0 {
						key := known[(mask+mode)%len(known)]
						raw[key] = malformed[mode-1]
						want[key] = false
						if rng.Intn(2) == 0 {
							key = known[rng.Intn(len(known))]
							delete(raw, key)
							want[key] = false
						}
					}
					unknown := []string{
						"", "*", PermissionExec + " ", strings.ToUpper(PermissionExec),
						fmt.Sprintf("unknown.%x.%x", rng.Uint64(), rng.Uint64()),
					}
					for _, key := range unknown {
						raw[key] = true
					}

					ps := PermissionSetFromMap(raw)
					if len(ps) != len(known) {
						t.Fatalf("seed=%d mask=%d mode=%d: got %d keys, want %d", seed, mask, mode, len(ps), len(known))
					}
					for _, key := range unknown {
						if ps.Has(key) {
							t.Fatalf("seed=%d mask=%d mode=%d: unknown key %q granted", seed, mask, mode, key)
						}
					}

					clone := ps.Clone()
					exported := ps.ToMap()
					for _, key := range known {
						if ps.Has(key) != want[key] || clone.Has(key) != want[key] || exported[key] != want[key] {
							t.Fatalf("seed=%d mask=%d mode=%d key=%q: parsed/copied grant differs from %t", seed, mask, mode, key, want[key])
						}
						raw[key] = !want[key]
						exported[key] = !want[key]
						if want[key] {
							clone.Revoke(key)
						} else {
							clone.Grant(key)
						}
						if ps.Has(key) != want[key] {
							t.Fatalf("seed=%d mask=%d mode=%d key=%q: input/clone/export mutation changed parsed permissions", seed, mask, mode, key)
						}
					}
				}
			}
		})
	}
}
