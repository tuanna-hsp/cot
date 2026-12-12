#!/usr/bin/env python3
"""The few GitHub API calls Twinbox makes, for scripts/e2e/m2.sh.

Usage: fake-github.py PORT TOKEN
"""
import json
import sys
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import parse_qs, urlparse

PORT, TOKEN = int(sys.argv[1]), sys.argv[2]
REPOS = [
    {"full_name": "acme/" + n, "private": n == "web", "default_branch": "main", "archived": False,
     "pushed_at": "2026-01-01T00:00:00Z"}
    for n in ("app", "web")
]
pulls = []


class Handler(BaseHTTPRequestHandler):
    def reply(self, code, body):
        data = json.dumps(body).encode()
        self.send_response(code)
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

    def handle_request(self, body=None):
        if self.headers.get("Authorization") != "Bearer " + TOKEN:
            return self.reply(401, {"message": "Bad credentials"})
        url = urlparse(self.path)
        if url.path == "/user":
            return self.reply(200, {"id": 1, "login": "alice", "name": "Alice"})
        if url.path == "/user/repos":
            return self.reply(200, REPOS)
        if url.path.endswith("/branches"):
            return self.reply(200, [{"name": "main"}, {"name": "dev"}])
        if url.path.endswith("/pulls") and body is not None:
            pulls.append({"number": 41 + len(pulls), "html_url": "https://github.com/acme/app/pull/%d" % (41 + len(pulls)),
                          "title": body["title"], "state": "open", "draft": body["draft"], "head": {"sha": "abc"}, "ref": body["head"]})
            return self.reply(201, pulls[-1])
        if url.path.endswith("/pulls"):
            head = parse_qs(url.query)["head"][0].split(":", 1)[1]
            return self.reply(200, [p for p in pulls if p["ref"] == head])
        if url.path.endswith("/check-runs"):
            return self.reply(200, {"check_runs": [{"status": "completed", "conclusion": "success"}]})
        return self.reply(404, {"message": "Not Found"})

    def do_GET(self):
        self.handle_request()

    def do_POST(self):
        self.handle_request(json.loads(self.rfile.read(int(self.headers["Content-Length"]))))

    def log_message(self, *args):
        pass


HTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
