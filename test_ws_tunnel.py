#!/usr/bin/env python3
"""Test WebSocket tunnel to Studio gateway via cloudflared"""
import websocket
import sys
import time

try:
    ws = websocket.create_connection(
        'wss://parker.ourproxy.sryze.cc/ws-tunnel',
        timeout=15
    )
    print("Connected", file=sys.stderr)
    
    # Send CONNECT target
    ws.send("CONNECT ifconfig.me:80")
    resp = ws.recv()
    print("Resp:", resp)
    
    # Send HTTP request
    http_req = "GET /ip HTTP/1.1\r\nHost: ifconfig.me\r\nConnection: close\r\n\r\n"
    ws.send(http_req)
    time.sleep(3)
    
    data = ws.recv()
    print("Data:", data[:500])
    ws.close()
except Exception as e:
    print("Error:", str(e), file=sys.stderr)
    sys.exit(1)
