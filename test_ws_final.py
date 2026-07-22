#!/usr/bin/env python3
"""Test WebSocket tunnel via cloudflared"""
import websocket
import sys
import time

ws = websocket.create_connection("wss://parker.ourproxy.sryze.cc/ws-tunnel", timeout=15)
sys.stderr.write("Connected\n")
ws.send("CONNECT ifconfig.me:80")
resp = ws.recv()
print("Resp:", resp)

http_req = "GET /ip HTTP/1.1\r\nHost: ifconfig.me\r\nConnection: close\r\n\r\n"
ws.send(http_req)
time.sleep(3)
data = ws.recv()
print("Data:", data[:200])
ws.close()
