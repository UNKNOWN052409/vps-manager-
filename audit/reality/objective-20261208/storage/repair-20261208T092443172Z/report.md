# Bounded storage repair

Implemented directly in `D:\all project\vps manager-latest`. No separate fork, deployment, reset, checkout, clean, commit, move, or delete. Existing dirty `manager.go` was captured before editing; existing untracked `storage38_test.go` remains byte-for-byte unchanged.

## Source changes

- Modified `sentry/internal/storage/manager.go`.
- Added `durability.go`, `durability_unix.go`, `durability_windows.go`, and `storage_security_test.go` in the same package.

The captured backend already checked io.Copy, cancellation, file Sync/Close, and used os.Root containment and atomic replacement. This repair adds directory/ancestor sync, POSIX 0600/0700 creation defaults, private staging during copying, reserved staging-key rejection/list filtering, and an explicit unsafe directory-sync bypass. ErrDurability means publication happened but directory persistence could not be confirmed. Five new regression tests cover failure semantics, ancestor sync, reserved names, permissions, and the explicit bypass.

## Unresolved caller findings and limitations

Read-only inspection found the separate listener in `sentry/cmd/agent/main.go` around lines 2795-2821 binding `:storagePort` with plain HTTP fallback and no visible authentication wrapper. Its PUT path around lines 2872-2881 ignores io.Copy and returns 201 without Sync. That file is outside authorized scope and remains unchanged by this repair.

The strict directory-sync implementation currently rejects Windows writes; callers must explicitly choose `UnsafeSkipDirectorySync` for weaker directory-entry durability or obtain a validated Windows implementation. Unix filesystems can also reject Sync. A post-rename ErrDurability leaves the new object visible. The `.storage38-` prefix is now reserved. Configured root paths remain trusted configuration; Delete durability is unchanged.

## Evidence and validation required

Formatting: `gofmt -d` returned exit 0, no output. Whitespace: scoped `git diff --check` returned exit 0 with only a working-copy LF/CRLF warning. Saved preimage hashes were rechecked. Tests/builds were not launched; no pass claim is made. One read-only offload inspection failed because remote rg was unavailable; no retry occurred.

Main agent must offload validation. From repo root on the worker:

```sh
go -C sentry test ./internal/storage
```

If main already runs `go -C sentry test ./...`, that covers this package; avoid duplicate suites. Batch independent checks in the main `ms-offload "msc rs batch --tasks-file tasks.txt"` invocation.

## Preserved evidence

`preimages.json` records capture time, original hashes/dirty status, saved copies, and planned new files. `report.json` records final source hashes, verified preimages, integration paths, findings, test names, commands, and limitations. Original copies are under `preimages/sentry/internal/storage/`.
