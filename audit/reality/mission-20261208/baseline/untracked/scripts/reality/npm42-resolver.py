"""Build a network-free contract fixture from the actual native agent resolver.

The emitted Go program executes the unchanged resolver functions, environment
reads, URL construction and TLS verification selection, but never dials a host.
"""
import hashlib
import json
from pathlib import Path
import re
import sys

source_path, output_path = map(Path, sys.argv[1:])
source = source_path.read_text()


def exact(pattern):
    matches = list(re.finditer(pattern, source, re.MULTILINE))
    assert len(matches) == 1, (pattern, len(matches))
    return matches[0].group(0)


pieces = {
    "parseAddr": exact(r"^func parseAddr\(addr string, def int\) \(string, int\) \{\n[\s\S]*?^\}"),
    "wsSchemeForPort": exact(r"^func wsSchemeForPort\(host string, port int\) string \{\n[\s\S]*?^\}"),
    "environment": exact(r'\tauthToken := os.Getenv\("NEXUS_AUTH_TOKEN"\)\n\tnexusAddr := os.Getenv\("NEXUS_ADDR"\)\n\tif nexusAddr == "" \{\n\t\tnexusAddr = "localhost:9090"\n\t\}'),
    "parse": exact(r"^\thost, port := parseAddr\(nexusAddr, 9090\)$"),
    "url": exact(r"^\s*nexusURL:\s+url.URL\{[^\n]+\},$").strip().removeprefix("nexusURL:").strip().removesuffix(","),
    "tls": exact(r'\t\tinsecure := os.Getenv\("SENTRY_TLS_INSECURE"\)\n\t\tif insecure == "" \{\n\t\t\tinsecure = os.Getenv\("FABRIC_TLS_INSECURE"\)\n\t\t\}'),
    "tlsConfig": exact(r"\t\tdialer.TLSClientConfig = &tls.Config\{\n\t\t\tInsecureSkipVerify: insecure == \"1\",\n\t\t\}").replace("dialer.TLSClientConfig =", "tlsConfig :="),
}
fixture = '''// Generated from native source; no networking, enrollment or admission.
package main
import ("crypto/tls"; "encoding/json"; "fmt"; "net"; "net/url"; "os"; "strconv")
''' + pieces["parseAddr"] + '\n' + pieces["wsSchemeForPort"] + '\nfunc main() {\n' + pieces["environment"] + '\n' + pieces["parse"] + '\nresolved := ' + pieces["url"] + '\n' + pieces["tls"] + '\n' + pieces["tlsConfig"] + '''
result := map[string]interface{}{
    "url": resolved.String(), "address": nexusAddr, "token": authToken,
    "legacy": os.Getenv("SENTRY_CORE_URL"), "schemeEnv": os.Getenv("SENTRY_WS_SCHEME"),
    "tlsInsecure": tlsConfig.InsecureSkipVerify,
    "node": os.Getenv("SENTRY_NODE_ID"), "group": os.Getenv("SENTRY_GROUP"),
    "storage": os.Getenv("SENTRY_DISABLE_STORAGE"), "offering": os.Getenv("SENTRY_OFFERING"),
    "args": os.Args[1:],
}
encoded, err := json.Marshal(result)
if err != nil { panic(err) }
fmt.Println("NPM42_RESOLVED " + string(encoded))
}
'''
output_path.write_text(fixture)
print(json.dumps({"native_sha256": hashlib.sha256(source_path.read_bytes()).hexdigest(),
                  "fixture_sha256": hashlib.sha256(fixture.encode()).hexdigest(),
                  "exact_pieces": pieces}, indent=2))
