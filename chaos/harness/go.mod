module github.com/omega-vps/chaos/harness

go 1.21

require (
	github.com/gorilla/websocket v1.5.3
	github.com/omega-vps/protocol v0.0.0
)

require golang.org/x/net v0.17.0 // indirect

replace github.com/omega-vps/protocol => ../../protocol
