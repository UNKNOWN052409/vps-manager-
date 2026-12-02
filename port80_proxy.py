#!/usr/bin/env python3
"""Reverse proxy: port 80 -> localhost:9010 (handles GET, POST, etc.)"""
import http.server
import urllib.request

TARGET = "http://localhost:9010"

class Proxy(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self._proxy("GET")
    
    def do_POST(self):
        content_length = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(content_length) if content_length > 0 else b""
        self._proxy("POST", body)
    
    def do_PUT(self):
        content_length = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(content_length) if content_length > 0 else b""
        self._proxy("PUT", body)
    
    def do_DELETE(self):
        self._proxy("DELETE")
    
    def do_PATCH(self):
        content_length = int(self.headers.get("Content-Length", 0))
        body = self.rfile.read(content_length) if content_length > 0 else b""
        self._proxy("PATCH", body)
    
    def _proxy(self, method, body=b""):
        try:
            url = TARGET + self.path
            req = urllib.request.Request(url, data=body if body else None,
                                         headers=dict(self.headers), method=method)
            resp = urllib.request.urlopen(req, timeout=10)
            self.send_response(resp.status)
            for k, v in resp.headers.items():
                self.send_header(k, v)
            self.end_headers()
            self.wfile.write(resp.read())
        except urllib.error.HTTPError as e:
            self.send_response(e.code)
            self.wfile.write(e.read() if hasattr(e, 'read') else str(e).encode())
        except Exception as e:
            self.send_error(502, str(e)[:200])
    
    def log_message(self, format, *args):
        pass  # quiet

if __name__ == "__main__":
    http.server.HTTPServer(("0.0.0.0", 80), Proxy).serve_forever()
