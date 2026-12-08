// Generated from native source; no networking, enrollment or admission.
package main
import ("crypto/tls"; "encoding/json"; "fmt"; "net"; "net/url"; "os"; "strconv")
func parseAddr(addr string, def int) (string, int) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return addr, def
	}
	port, err := strconv.Atoi(portStr)
	if err != nil {
		return host, def
	}
	return host, port
}
func wsSchemeForPort(host string, port int) string {
	if s := os.Getenv("SENTRY_WS_SCHEME"); s != "" {
		return s
	}
	// Port 443 implies WSS (WebSocket Secure over HTTPS)
	if port == 443 {
		return "wss"
	}
	return "ws"
}
func main() {
	authToken := os.Getenv("NEXUS_AUTH_TOKEN")
	nexusAddr := os.Getenv("NEXUS_ADDR")
	if nexusAddr == "" {
		nexusAddr = "localhost:9090"
	}
	host, port := parseAddr(nexusAddr, 9090)
resolved := url.URL{Scheme: wsSchemeForPort(host, port), Host: net.JoinHostPort(host, strconv.Itoa(port)), Path: "/ws"}
		insecure := os.Getenv("SENTRY_TLS_INSECURE")
		if insecure == "" {
			insecure = os.Getenv("FABRIC_TLS_INSECURE")
		}
		tlsConfig := &tls.Config{
			InsecureSkipVerify: insecure == "1",
		}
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
