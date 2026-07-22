import socket, ssl, os, time, base64 as b64

s = socket.socket()
s.settimeout(10)
s.connect(("127.0.0.1", 9443))
ctx = ssl.create_default_context()
ctx.check_hostname = False
ctx.verify_mode = ssl.CERT_NONE
ssl_sock = ctx.wrap_socket(s, server_hostname="localhost")

# WS upgrade
key = b64.b64encode(os.urandom(16)).decode()
req = "GET /ws-tunnel HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
ssl_sock.send(req.encode())
resp = ssl_sock.recv(4096).decode()
print("UPG:" + str(resp[:80]))

# CONNECT localhost:9010
payload = b"CONNECT localhost:9010"
mask = os.urandom(4)
frame = b"\x81" + bytes([0x80 | len(payload)]) + mask + bytes([payload[i] ^ mask[i % 4] for i in range(len(payload))])
ssl_sock.send(frame)
time.sleep(0.5)
resp2 = ssl_sock.recv(4096)
print("CONN:" + str(resp2[:50]))

# Send HTTP request through tunnel
hreq = b"GET /health HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"
mask2 = os.urandom(4)
frame2 = b"\x82" + bytes([0x80 | len(hreq)]) + mask2 + bytes([hreq[i] ^ mask2[i % 4] for i in range(len(hreq))])
ssl_sock.send(frame2)
time.sleep(0.5)
resp3 = ssl_sock.recv(8192)
print("ML:" + str(resp3[:200]))
ssl_sock.close()
print("TUNNEL_OK")
