---
verified: true
ceiling_level: false
mock_free: scoped_only_not_full_repo
real_data: true
self_tested: true
production_grade: false
mode: loop7-system-object-put-get-delete
date: 2026-07-14
label: LOOP 7 system - Core+2 sentry object put/get/delete - PASS (partial)
---

# LOOP 7 system - real process object Put/Get/Delete

## Proven
- Built real fabric-server + sentry-agent binaries
- Started Core with absolute FABRIC_OBJECT_ROOT
- Connected 2 real sentry processes (cell-a, cell-b)
- POST /api/objects returned locations including cell:cell-a and cell:cell-b (+ memory)
- Object bytes present on disk under hashed filename under FABRIC_OBJECT_ROOT
- GET /api/objects?key= returned payload
- DELETE /api/objects?key= removed object; GET no longer returns payload

## File
- nexus/internal/objectfabric/system_object_test.go (//go:build system)

## Command
cd nexus
go test ./internal/objectfabric/ -tags=system -count=1 -v -run TestRealProcess_ObjectPutGetDelete -timeout 300s
# PASS ~12s
# locations=[memory cell:cell-b cell:cell-a]

## Not true
- Full distributed memory fabric / ring / RS
- Production multi-region object store
- AIR complete / ceiling
- Default object root without FABRIC_OBJECT_ROOT
