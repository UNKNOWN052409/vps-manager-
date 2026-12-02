---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: loop7-real-object-cell-minimal
date: 2026-07-14
label: LOOP 7 v1 minimal - read_file + CellBackend + fail-closed Put - PASS (partial)
---

# LOOP 7 v1 minimal — real object path (partial organism)

## What was proven
1. **Sentry real FS:** `doReadFile` + `doWriteFile` roundtrip; Execute full gate (ValidateCommand + ActionCap + switch).
2. **Protocol:** `read_file` allowed at CapWrite; unknown actions still rejected.
3. **CellBackend:** Store/Load via write_file/read_file command shape against **real disk** (protocol-shaped sender, not CommandResultFromValidation).
4. **Fabric Put:** fail-closed when all backends fail; Locations = successful backends only; Get works after memory backend removed (cell path).

## Files
- protocol/validation.go + validation_test.go
- sentry/cmd/agent/main.go (doReadFile)
- sentry/cmd/agent/read_file_test.go
- nexus/internal/objectfabric/cell_backend.go
- nexus/internal/objectfabric/fabric.go (Put honesty + UnregisterBackend)
- nexus/internal/objectfabric/cell_backend_test.go
- nexus/cmd/server/main.go (GET ?key=, FABRIC_OBJECT_ROOT cell register)
- this vault note

## What was NOT done
- Full sentry binary multi-process E2E
- distributedfabric ring / RS erasure production
- delete_file
- AIR / ceiling / multipath
- Intent CLI object UX

## Commands (exit 0)
```
cd protocol && go test . -count=1 -run "ReadFile|Unknown|ActionCap"
# PASS

cd sentry && go test ./cmd/agent/ -count=1 -run "ReadFile|DoRead|DoWriteFileWrites|Execute_ReadFile"
# PASS (roundtrip, relative, missing, oversize, Execute gate)

cd nexus && go test ./internal/objectfabric/ -count=1 -v
# PASS (StoreLoad real disk, PutGet after memory removed, fail-closed Put)

cd nexus && go build ./cmd/server   # 0
go vet ./internal/objectfabric/     # 0
```

## Brutal honesty
Verified: read_file is real; object Put/Get can use a cell-shaped backend on real disk; API can register cell backends when FABRIC_OBJECT_ROOT is absolute.
Not true: multi-cell memory fabric complete; Core+2-sentry production proof; world-class object store.
Falsify: doReadFile tests fail on real FS; Fabric_PutGet_CellAfterMemoryRemoved fails if Locations/Get ignore cell backend.
