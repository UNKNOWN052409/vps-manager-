#!/usr/bin/env python3
"""Debug gateway WS response via raw HTTP"""
import socket

s = socket.socket()
s.settimeout(5)
s.connect(("127.0.0.1", 20000))

key = "dGhlIHNhbXBsZSBub25jZQ=="
# Build raw HTTP upgrade request with proper CRLF
req_lines = [
    "GET /ws-tunnel HTTP/1.1",
    "Host: localhost:20000",
    "Upgrade: websocket",
    "Connection: Upgrade",
    "Sec-WebSocket-Key: " + key,
    "Sec-WebSocket-Version: 13",
    "",
    ""
]
req = "\r\n".join(req_lines)

s.send(req.encode())
resp = s.recv(4096)
print(repr(resp[:300]))
s.close()
