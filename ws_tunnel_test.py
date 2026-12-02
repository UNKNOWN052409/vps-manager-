import socket, ssl, base64, hashlib, struct, os, time

# WebSocket client connect to tunnel-server
s = socket.socket()
s.settimeout(10)
s.connect(("127.0.0.1", 9444))
ctx = ssl.create_default_context()
ctx.check_hostname = False
ctx.verify_mode = ssl.CERT_NONE
ssl_sock = ctx.wrap_socket(s, server_hostname="localhost")

# WS upgrade
key = base64.b64encode(os.urandom(16)).decode()
req = "GET /ws-tunnel HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Key: " + key + "\r\nSec-WebSocket-Version: 13\r\n\r\n"
ssl_sock.send(req.encode())
resp = ssl_sock.recv(4096).decode()
print("UPGRADE:", resp[:300])

# Send CONNECT frame (masked)
payload = b"CONNECT localhost:9010"
mask = os.urandom(4)
frame = b"\x81" + bytes([0x80 | len(payload)]) + mask + bytes([payload[i] ^ mask[i % 4] for i in range(len(payload))])
ssl_sock.send(frame)

# Wait for response
time.sleep(1)
try:
    ssl_sock.settimeout(3)
    resp = ssl_sock.recv(4096)
    print("RESPONSE:", resp[:200])

    # If connected, we can now send/recv binary frames as a tunnel
    if b"connected" in resp:
        print("TUNNEL ESTABLISHED!")
        
        # Send a GET /health request to ML engine through the tunnel
        http_req = b"GET /health HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"
        mask2 = os.urandom(4)
        frame2 = b"\x82" + bytes([0x80 | len(http_req)]) + mask2 + bytes([http_req[i] ^ mask2[i % 4] for i in range(len(http_req))])
        ssl_sock.send(frame2)
        
        time.sleep(1)
        resp2 = ssl_sock.recv(8192)
        print("ML RESPONSE:", resp2[:500])
except Exception as e:
    print("ERR:", e)

ssl_sock.close()
