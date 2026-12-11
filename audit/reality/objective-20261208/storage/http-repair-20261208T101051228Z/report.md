# Storage repair handoff — 2026-12-08

Implementation is finished in the shared repository `D:\all project\vps manager-latest`; no separate fork and no deployment. Source is frozen for main-owned validation. No test/build suite was run by this extension.

Changed in this phase: `sentry/cmd/agent/main.go` (only the three authorized storage methods, adjacent comments, obsolete `path` import), new `sentry/cmd/agent/storage_http.go`, `storage_http_test.go`, and new `sentry/internal/storage/http_access.go`, `http_access_test.go`. The five prior storage repair files remain included in `source-manifest.json` and the `source-overlay/` integration snapshot.

Storage now requires `SENTRY_STORAGE_TOKEN` (32-4096 bearer characters), compares a fixed digest in constant time, defaults to `SENTRY_STORAGE_BIND=127.0.0.1`, requires explicit TLS for remote binds, and defaults `SENTRY_STORAGE_ADVERTISE=false`. Set `SENTRY_STORAGE_TLS_CERT` and `SENTRY_STORAGE_TLS_KEY` outside the export for remote access. No connection-token reuse or generated TLS fallback. CLI/environment examples and exact Nexus call-site follow-ups are in [nexus-wiring.md](nexus-wiring.md).

Filesystem operations reuse the repaired `LocalBackend`/`os.Root`. Requests reject traversal and unsafe aliases; legacy TLS names and file aliases are blocked/hidden. Open descriptors supply GET/HEAD/range reads. Complete uploads publish by atomic replacement only after file sync/close, followed by directory sync. Copy/cancel errors preserve the previous object. A post-publication sync failure returns HTTP 500 and `X-Sentry-Storage-Outcome: applied-durability-unconfirmed`; inspect state before retrying. Recursive DELETE is confined but not transactional.

Nexus is not wired for bearer auth. Main must edit `nexus/cmd/server/ws.go` (TypeStorageMount), `nexus/internal/mount/manager.go` (AddNode), and `nexus/internal/mount/bridge.go` (HTTPBackend). Supply a trusted per-node token, attach it to every request, enforce remote HTTPS and certificate trust, and wait for/check mutation responses, including writer Close. Keep advertisement off until this works. No Nexus source was edited here.

Evidence: [preservation-check.json](preservation-check.json) returned exit 0: the main preimage hash matches and all non-storage content is preserved; the existing dirty `storage38_test.go` is unchanged. Preimages are in `preimages/` and the prior repair directory recorded in [report.json](report.json). SHA256 values and frozen integration paths are in [source-manifest.json](source-manifest.json).

Validation is pending. Formatting offload failed before SSH launch with `StandardOutputEncoding is only supported when standard output is redirected`; no retry, no local fallback, no test pass claim. User-reported 21-slot probe success and offline module cache verification are separate evidence. Main should integrate this overlay into `/root/projects/omega-objective-20261208/source-interim/repo`, then run the commands in [validation-commands.txt](validation-commands.txt) once in its combined ms-cluster batch:

```sh
cd /root/projects/omega-objective-20261208/source-interim/repo/sentry
GOPROXY=off GOSUMDB=off GOMODCACHE=/tmp/session25-modules-20261208 go test -race -count=1 ./internal/storage ./cmd/agent
```

Windows directory fsync remains unsupported by the prior durability layer. Strict mutation failures can occur after applying; only an explicit `SENTRY_STORAGE_UNSAFE_SKIP_DIRECTORY_SYNC=true` bypasses directory sync and weakens crash durability. Local root configuration/administration is trusted. Full limitations and all exact changes are in the JSON report.

Added regression test names (all unexecuted here):

- `TestStorageHTTPConfigSecureDefaults` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPConfigRejectsUnsafeSettings` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPConfigExplicitTLS` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPRequiresBearerForEveryMethod` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPRejectsUnsafePaths` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPRejectsSymlinkEscapes` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPPutFailurePreservesObjects` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPPutPublishesOnlyAfterCompleteUpload` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPDurabilityFailureIsNotCreated` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPGetHeadRangeAndListing` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPDirectoryMutations` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPDirectoryCancellationIsNotPartialSuccess` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPHidesTLSMaterialAndAliases` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPRejectsTLSMaterialInExport` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPAdvertisementRequiresRemoteTLSOptIn` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPHandlerUnavailableBeforeListener` — `sentry/cmd/agent/storage_http_test.go`
- `TestStorageHTTPServerFailsClosedBeforeBind` — `sentry/cmd/agent/storage_http_test.go`
- `TestHTTPAccessRejectsEscapingSymlinks` — `sentry/internal/storage/http_access_test.go`
- `TestHTTPAccessReadsPinnedFileAfterReplacement` — `sentry/internal/storage/http_access_test.go`
- `TestHTTPAccessDirectorySyncFailureReportsAppliedMutation` — `sentry/internal/storage/http_access_test.go`
- `TestHTTPAccessRemoveTreeProtectsRootAndExternalChildren` — `sentry/internal/storage/http_access_test.go`
- `TestHTTPAccessCancellationPreventsMutation` — `sentry/internal/storage/http_access_test.go`
- `TestPutStreamReportsPublishedObjectWhenDirectorySyncFails` — `sentry/internal/storage/storage_security_test.go`
- `TestPutStreamSyncsPublicationAndAncestors` — `sentry/internal/storage/storage_security_test.go`
- `TestPutStreamRejectsAndHidesReservedStagingNames` — `sentry/internal/storage/storage_security_test.go`
- `TestNewObjectsUsePrivatePermissions` — `sentry/internal/storage/storage_security_test.go`
- `TestUnsafeSkipDirectorySyncIsExplicit` — `sentry/internal/storage/storage_security_test.go`
