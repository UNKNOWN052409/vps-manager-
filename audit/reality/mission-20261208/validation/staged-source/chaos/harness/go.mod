module github.com/omega-vps/chaos/harness

go 1.25.0

require (
	github.com/gorilla/websocket v1.5.3
	github.com/omega-vps/protocol v0.0.0
)

replace github.com/omega-vps/protocol => ../../protocol
