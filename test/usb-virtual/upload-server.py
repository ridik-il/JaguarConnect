"""Static file server for /share plus PUT /<name> -> /vm/out/<name>."""
import http.server
import os
class H(http.server.SimpleHTTPRequestHandler):
    def do_PUT(self):
        n = os.path.basename(self.path)
        os.makedirs("/vm/out", exist_ok=True)
        with open("/vm/out/" + n, "wb") as f:
            f.write(self.rfile.read(int(self.headers["Content-Length"])))
        self.send_response(201)
        self.end_headers()
    def log_message(self, *a):
        pass
os.chdir("/share")
http.server.ThreadingHTTPServer(("0.0.0.0", 8000), H).serve_forever()
