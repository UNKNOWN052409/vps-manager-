Reservoir CLI source freeze — December 8, 2026

Implemented directly in D:/all project/vps manager-latest. Only the reservoir case in nexus/cmd/fabric/main.go changed; added reservoir_display.go and reservoir_display_test.go. The original complete main.go and SHA256 are preserved in this directory. Content outside the case matches the preimage exactly, including original line endings and encoding marker.

The pure formatter consumes the current reservoir API envelope. It labels aggregate capacity as reported inventory, shows available/configured/reported/independent-resource state, reason and scope, and keeps missing or invalid CPU/RAM/disk/GPU values unknown. Valid zero remains zero; positive fractions are preserved. Stale or disconnected host metrics stay unknown. Disk byte totals display as GiB. Legacy payloads remain unverified inventory and do not establish authenticated availability. Other num calls and commands are untouched.

Six new test roots cover the response envelope and lack of mutation, missing/null/invalid/zero metrics, stale/disconnected samples, empty versus unavailable inventory, legacy provenance, and actual HTTP command wiring. Synthetic fixtures are presentation tests, not production or independent resource proof.

No tests, builds or offloads were run here. Only targeted formatting, edit-boundary/encoding comparison, preimage SHA256, and test-root enumeration were performed. Main owns all validation on ms-cluster; its all-Nexus batch can subsume the focused selector below without a duplicate run. Cache availability was reported by the user and was not independently verified here.

Focused selector: ^(TestReservoirDisplayReality|TestCmdInspectReservoir_|TestCmdInspect_Reservoir$)

Command from the repository root on ms-cluster:

```sh
GOMODCACHE=/tmp/session25-modules-20261208 GOPROXY=off GOSUMDB=off go test -race -count=1 -timeout=10m -run '^(TestReservoirDisplayReality|TestCmdInspectReservoir_|TestCmdInspect_Reservoir$)' ./nexus/cmd/fabric
```

Remaining: compile/race/integration validation; server connection/reservation wiring; trusted configuration provenance; independent resource attestation. This CLI repair does not establish available reservations, production reachability or measured throughput. Exact source hashes, test roots, examined paths and artifact paths are in assessment.json.
