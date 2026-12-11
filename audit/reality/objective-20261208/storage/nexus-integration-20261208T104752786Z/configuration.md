# Nexus storage configuration and handoff

The implementation is in the shared repository `D:\all project\vps manager-latest`; there is no separate fork. Nexus registration now resolves the authenticated connection's node ID through an operator-owned file, verifies HTTPS including the hostname, and completes an authenticated root-directory probe before publishing the backend. Discovery supplies capabilities only. Its URL, port, mount ID, Auth fields, bearer credentials, and CA fields never establish client trust.

No new CLI flags were introduced. Set the environment variable before starting the existing Nexus command:

```sh
export NEXUS_NODE_STORAGE_CONFIG=/etc/omegavps/nexus/storage-nodes.json
```

The configuration file must be an absolute path. A concrete file shape is:

```json
{
  "nodes": {
    "node-1": {
      "base_url": "https://storage-node-1.example.internal:8081",
      "token_file": "credentials/node-1.token",
      "ca_file": "trust/storage-ca.pem"
    }
  }
}
```

Use the real authenticated node ID as the map key and an endpoint reachable from Nexus. The certificate must contain that endpoint's hostname or IP address in its subject alternative names. Only an HTTPS origin is accepted; URL credentials, additional paths, query strings, fragments, and invalid ports are rejected. Token and CA paths are absolute or relative to the configuration file's directory. The token file contains the same storage credential supplied to that node's Sentry, with an optional final newline. Tokens must contain 32–4096 bearer-token characters. Prefer a distinct random credential per node. `ca_file` is optional: omitting it uses operating-system trust; setting it uses only certificates from that file. There is no insecure certificate-verification option.

Keep the configuration, token files, CA files, and their parent directories writable only by the trusted operator. Restrict token read access to the Nexus service identity (for example mode 0600 or equivalent Windows ACLs). Ownership and ACL policy are an operator responsibility; the loader checks regular-file type and size, not ownership or permissions. Configuration is reloaded on registration; an existing verified backend retains its credentials until successful replacement or removal. A failed replacement leaves the previous verified backend available.

On the corresponding Sentry, configure the existing environment-based storage listener:

```sh
export SENTRY_STORAGE_BIND=0.0.0.0
export SENTRY_STORAGE_PORT=8081
export SENTRY_STORAGE_TLS_CERT=/etc/omegavps/storage/node-1.crt
export SENTRY_STORAGE_TLS_KEY=/etc/omegavps/storage/node-1.key
export SENTRY_STORAGE_TOKEN="$(cat /etc/omegavps/storage/node-1.token)"
export SENTRY_STORAGE_ADVERTISE=true
```

The two token files must hold the same credential. Store TLS material outside the exported storage directory. The existing Sentry command reads these environment variables. The default bind remains loopback, authentication remains mandatory, and advertisement remains disabled unless explicitly enabled. Remote advertisement requires configured TLS and a non-loopback bind. `NEXUS_AUTH_TOKEN` is separate from storage credentials. Leave `SENTRY_STORAGE_UNSAFE_SKIP_DIRECTORY_SYNC` unset to retain directory persistence checks. Missing operator configuration causes Nexus to reject registration rather than use advertised trust.

No additional Nexus wiring is required in the owned storage path: the WebSocket storage branch calls `AddAdvertisedNode` using its authenticated connection node ID, returns `mounted` only after the probe succeeds, and reports `error` otherwise. Operator provisioning, credential delivery, certificate issuance, and enabling the advertisement remain operational steps; none were deployed by this change.

Every HTTP backend request uses the configured bearer credential. All redirects are rejected, environment proxies are bypassed for this transport, and request URLs are built from escaped paths. Upload `Close` waits for the response and checks statuses, body-close errors, write errors, and the server's durability outcome. Rename streams copy-then-delete and preserves the original on failed copies, lost acknowledgements, rejected statuses, or unconfirmed destination durability. Rename is not transactional: after a confirmed copy, a delete failure can leave both names; concurrent external changes are not conditionally locked. A lost delete acknowledgement can make the final source state uncertain. The request timeout is two minutes; the initial registration probe normally has a 15-second deadline. Listings are limited to 8 MiB, configuration and CA files to 1 MiB each, and configuration to 4096 nodes.

Source and tests have not been compiled or executed in this phase. Main owns the single cluster formatting/validation batch. `source-overlay/` is a handoff snapshot with SHA256 in `source-manifest.json`; it has not been copied to the remote interim tree by this agent. Refresh the final candidate before running the commands in `validation-commands.txt`. The full `ws.go` snapshot includes preserved prior work: apply only its storage branch if integrating into a different or newer tree. This report supersedes the earlier Sentry handoff's open Nexus client-wiring followup.
