# Nexus storage source handoff

Source implementation is complete in the shared target repository; formatting, compilation and tests are pending the main agent cluster batch. No local tests/builds, duplicate offload or deployment were performed.

Changed files:
- `nexus/internal/mount/manager.go` (preimage and SHA256 in preimages.json)
- `nexus/internal/mount/bridge.go` (preimage and SHA256 in preimages.json)
- `nexus/cmd/server/ws.go` (preimage and SHA256 in preimages.json)
- `nexus/internal/mount/storage_http_test.go` (new file; absence recorded in preimages.json)
- `nexus/internal/mount/storage_config_test.go` (new file; absence recorded in preimages.json)

Changes:
- Operator-owned NEXUS_NODE_STORAGE_CONFIG maps authenticated node IDs to HTTPS origin, token_file and optional ca_file; advertised connection details and secrets are ignored.
- TLS certificate/hostname verification and authenticated bounded root-listing probe precede publication; cancellation/removal cannot publish an in-flight registration.
- All HTTP requests carry the configured bearer credential, escape paths, reject unsafe path syntax and redirects, and check exact operation statuses and response-close errors.
- Upload Close synchronously waits for the final response and propagates network, write, status and applied-durability-unconfirmed errors.
- Rename streams its copy, aborts truncated source reads, and deletes the source only after confirmed destination completion; lost acknowledgements preserve the source.
- Only the WebSocket storage switch branch changed: it uses authenticated nodeID and reports mounted only after verified registration; existing telemetry source is preserved.

Evidence: preimages and source-overlay SHA256 matched at capture. WebSocket non-storage preservation: 
True
 (normalized line endings). See preservation-check.json for mount-file prefix/import checks. These are source checks, not passing test evidence.

Configuration: NEXUS_NODE_STORAGE_CONFIG points to an absolute operator-owned JSON mapping of node ID to base_url, token_file and optional ca_file. See configuration.md for exact schema and Sentry environment setup. No additional Nexus source wiring remains within the owned storage integration.

Main validation: refresh the final candidate first; use validation-commands.txt in the existing cluster batch. The source-overlay snapshot has not been copied to the interim tree by this agent.

Dedicated tests added (not executed):
- `TestStorageHTTPBackendRequiresTrustedHTTPSCredentials`
- `TestStorageHTTPBackendVerifiesCertificateAndHostname`
- `TestStorageHTTPBackendBearerAndEscapedPathsForEveryOperation`
- `TestStorageHTTPBackendRejectsUnsafePathsBeforeRequest`
- `TestStorageHTTPBackendCloseWaitsForUploadResponse`
- `TestStorageHTTPBackendMutationStatusesAndDurability`
- `TestStorageHTTPBackendRejectsRedirectsWithoutLeakingBearer`
- `TestStorageHTTPBackendRejectsFailedOrUnsafeListings`
- `TestStorageHTTPBackendRenamePreservesSourceUntilConfirmed`
- `TestStorageHTTPBackendRenameReadFailurePreservesSource`
- `TestStorageHTTPBackendCloseCancelsActiveRequests`
- `TestNodeStorageMountUsesOnlyTrustedOperatorMapping`
- `TestNodeStorageMountRejectsInsecureAnnouncementsBeforeProbe`
- `TestNodeStorageMountFailsClosedWithoutValidOperatorConfig`
- `TestNodeStorageEndpointAssertionCannotRedirectCredential`
- `TestNodeStorageFailedReplacementKeepsVerifiedBackend`
- `TestNodeStorageRemovedDuringProbeCannotResurrect`
- `TestNodeStorageCanceledProbeDoesNotPublish`

Limitations and operational followups:
- Compile, gofmt and HTTP/TLS test results are pending the main agent cluster batch. No local tests/builds/formatting and no duplicate offload were launched.
- Operator must provision per-node matching tokens, a reachable HTTPS origin and trusted certificates, then explicitly enable Sentry advertisement. Nothing was deployed.
- Rename is copy-then-delete, not atomic across names or protected against concurrent external edits. Delete failure may leave both names; lost delete acknowledgement can make the source state uncertain.
- Trusted config/credential/CA ownership and directory ACLs are operator responsibilities; loader checks type and size, not ownership or permissions. Existing mounted credentials change on successful registration/replacement.
- HTTP requests time out after two minutes; listings are capped at 8 MiB and operator config/CA files at 1 MiB. Directory persistence remains platform/filesystem dependent and server uncertainty is returned as an error.
- Remote interim source has not been updated by this phase; main must refresh the final candidate before validation. Apply only the storage branch of ws.go when merging into a newer tree.

Machine-readable report: report.json. Exact path/hash inventory: source-manifest.json and preimages.json. This Nexus report supersedes the earlier Sentry handoff open client-wiring followup.
