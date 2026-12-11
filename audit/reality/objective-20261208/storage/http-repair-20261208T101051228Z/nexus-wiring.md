# Nexus storage follow-up for main (read-only inspection; no Nexus edits by this agent)

The active client is HTTPBackend in nexus/internal/mount/bridge.go, not the disabled connector in nexus/internal/storage/connectors.go. The inspected source advertises a successful mount without credential plumbing or a successful authenticated probe.

1. nexus/cmd/server/ws.go, TypeStorageMount handling around lines 522-563: require remote HTTPS and the advertised auth=bearer capability; resolve a per-node storage credential from trusted Nexus configuration. Do not accept or log the credential in node advertisements. The current call around line 548 is nodeStorageMgr.AddNode(nodeID, baseURL). Replace its plumbing only after defining the trusted credential source; no such source is implemented in this repair. Probe authenticated storage access and report a failure instead of unconditional mounted success.
2. nexus/internal/mount/manager.go, NodeStorageManager.AddNode around lines 220-240: pass that per-node credential plus TLS trust configuration to the backend. The current line around 232 is NewHTTPBackend(baseURL), which has no token argument.
3. nexus/internal/mount/bridge.go, HTTPBackend around lines 891-1078: introduce a request helper that applies Authorization: Bearer to every GET/HEAD/PUT/MKCOL/DELETE, including List's fallback GET. Replace client.Get calls. Require HTTPS for remote endpoints and validate the server certificate against the advertised node IP/SAN using configured trust or a deliberate certificate pin. Do not set InsecureSkipVerify. Reject downgrade and cross-origin redirects when attaching credentials. Encode filesystem paths using URL path escaping; the existing string concatenation mishandles names containing URL delimiters.
4. HTTPBackend.OpenWrite around lines 937-956: its pipe writer currently closes before the HTTP result is known. Return a writer whose Close closes the request body, waits for the response/error, checks the status, and returns any non-2xx error. Unblock both sides on transport failure. Preserve X-Sentry-Storage-Outcome: applied-durability-unconfirmed as an uncertain, already-applied outcome; do not blindly retry it.
5. HTTPBackend.Mkdir and Remove around lines 1014-1040: check response status and propagate errors; preserve the same durability outcome header. Rename depends on these operations and must not delete the source after an unconfirmed/failed write.
6. After that wiring and trust are validated, set SENTRY_STORAGE_ADVERTISE=true on the agent. Until then leave it false. The agent mount options are port=<configured port>, tls=true, auth=bearer; they never carry the token, local path, or private key. Nexus currently ignores auth, so opting in now does not create a usable authenticated mount.

Agent CLI/environment, Linux examples (documentation only; no commands executed):

```sh
export SENTRY_STORAGE_TOKEN="$(openssl rand -hex 32)"
export SENTRY_STORAGE_DIR=/opt/omegavps/mesh
export SENTRY_STORAGE_PORT=8081
export SENTRY_STORAGE_BIND=127.0.0.1
export SENTRY_STORAGE_ADVERTISE=false
./sentry
```

Provision the generated token through a secret channel into the eventual trusted per-node Nexus configuration. It must be 32-4096 bearer-token characters. NEXUS_AUTH_TOKEN is not reused.

For remote service, configure these before starting the agent:

```sh
export SENTRY_STORAGE_BIND=0.0.0.0
export SENTRY_STORAGE_TLS_CERT=/etc/omegavps/storage/tls.crt
export SENTRY_STORAGE_TLS_KEY=/etc/omegavps/storage/tls.key
export SENTRY_STORAGE_ADVERTISE=false
./sentry
```

Certificates and keys must be outside SENTRY_STORAGE_DIR. Existing explicitly supplied SENTRY_TLS_CERT/SENTRY_TLS_KEY are accepted only if the storage-specific pair is absent; a partial, invalid or unreadable pair disables storage. Generated/cached legacy self-signed TLS is never used as fallback. A remote bind without explicit TLS is rejected. Certificate SAN/trust must match the node IP Nexus actually uses.

SENTRY_DISABLE_STORAGE=true disables this listener. SENTRY_STORAGE_UNSAFE_SKIP_DIRECTORY_SYNC=true is an explicit unsafe opt-out for unsupported directory fsync; default false. Windows currently requires that opt-out for successful mutations, or strict operations report errors (possibly after publication). File fsync and atomic replacement remain required even with the opt-out. Two-minute read/write timeouts bound each HTTP request; longer transfers may fail and callers must inspect the result.