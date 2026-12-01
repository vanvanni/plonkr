"""Simulated Proxmox API for real-SSH acceptance; never contacts a hypervisor."""

import hashlib
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
import ssl
import subprocess
import threading
from urllib.parse import parse_qs, urlsplit


class API:
    def __init__(self, directory):
        directory.mkdir()
        cert, key = directory / "cert.pem", directory / "key.pem"
        subprocess.run(["openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes",
                        "-keyout", str(key), "-out", str(cert), "-days", "1",
                        "-subj", "/CN=plonkr-api-fixture"], check=True,
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        self.fingerprint = hashlib.sha256(ssl.PEM_cert_to_DER_cert(cert.read_text())).hexdigest()
        self.exists, self.running = False, False
        self.config, self.mutations = {}, []
        self.discovery_calls = 0
        fixture = self

        class Handler(BaseHTTPRequestHandler):
            def log_message(self, *args):
                pass

            def handle_api(self):
                if self.headers.get("Authorization") != "PVEAPIToken=plonkr@pve!deploy=fixture-token-secret":
                    self.send_error(401)
                    return
                path = urlsplit(self.path).path.removeprefix("/api2/json")
                form = parse_qs(self.rfile.read(int(self.headers.get("Content-Length", 0))).decode())
                get = lambda key: form.get(key, [""])[0]
                data = None
                if self.command != "GET":
                    fixture.mutations.append((self.command, path, form))
                if path == "/cluster/resources":
                    data = [{"vmid": 120, "node": "pve1", "type": "lxc"}] if fixture.exists else []
                elif "/tasks/" in path and path.endswith("/log"):
                    data = [{"t": "WARN: fixture warning from completed creation"}]
                elif "/tasks/" in path:
                    exit_status = "WARNINGS: 1" if ":create:" in path else "OK"
                    data = {"status": "stopped", "exitstatus": exit_status}
                elif path == "/nodes/pve1/lxc" and self.command == "POST":
                    if fixture.exists:
                        self.send_error(500)
                        return
                    fixture.exists = True
                    fixture.config = {
                        "hostname": get("hostname"), "description": get("description"),
                        "cores": int(get("cores")), "memory": int(get("memory")),
                        "rootfs": "local-lvm:vm-120-disk-0,size=16G",
                        "net0": get("net0"), "unprivileged": 1, "digest": "created",
                        "features": get("features"),
                    }
                    data = "UPID:pve1:123:create:120:fixture:"
                elif path.endswith("/config") and self.command == "GET":
                    data = fixture.config
                elif path.endswith("/config") and self.command == "PUT":
                    if get("digest") != fixture.config["digest"]:
                        self.send_error(409)
                        return
                    for name in form:
                        if name != "digest":
                            fixture.config[name] = get(name)
                    fixture.config["digest"] = "updated"
                elif path.endswith("/status/current"):
                    data = {"status": "running" if fixture.running else "stopped"}
                elif path.endswith("/status/start"):
                    fixture.running = True
                    data = "UPID:pve1:123:start:120:fixture:"
                elif path.endswith("/interfaces"):
                    fixture.discovery_calls += 1
                    # The first response has no lease yet, forcing runtime discovery to retry.
                    data = [] if fixture.discovery_calls == 1 else [
                        {"name": "lo", "inet": "127.0.0.1/8"},
                        {"name": "eth0", "ip-addresses": [{"ip-address": "192.0.2.120"}]},
                    ]
                else:
                    self.send_error(404)
                    return
                payload = json.dumps({"data": data}).encode()
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            do_GET = do_POST = do_PUT = do_DELETE = handle_api

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        context = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
        context.load_cert_chain(cert, key)
        self.server.socket = context.wrap_socket(self.server.socket, server_side=True)
        self.endpoint = f"https://127.0.0.1:{self.server.server_port}"
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)

    def __enter__(self):
        self.thread.start()
        return self

    def __exit__(self, *args):
        self.server.shutdown()
        self.server.server_close()
        self.thread.join()
