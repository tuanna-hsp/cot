# A web app on localhost:3000 whose page calls its API on localhost:8000, as
# many projects do in development. For the preview flow.
import http.server
import threading

PAGE = b"""<!doctype html><html lang="en"><title>Shop</title><h1>Shop</h1><p id="out">Loading</p>
<button onclick="history.pushState(null, '', '/cart')">Cart</button><script>
(async () => {
  const api = "http://localhost:8000";
  await fetch(api + "/login", { method: "POST", credentials: "include" });
  document.cookie = "theme=dark";
  out.textContent = await (await fetch(api + "/me", { credentials: "include" })).text() + " | page: " + document.cookie;
})().catch((e) => { out.textContent = String(e); });
</script>"""


class Handler(http.server.BaseHTTPRequestHandler):
    def reply(self, body, **headers):
        self.send_response(200)
        for k, v in headers.items():
            self.send_header(k.replace("_", "-"), v)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)


class App(Handler):
    def do_GET(self):
        self.reply(PAGE, Content_Type="text/html; charset=utf-8", X_Frame_Options="DENY")


class Api(Handler):
    def do_POST(self):
        self.reply(b"", Set_Cookie="sid=alice; HttpOnly; Path=/")

    def do_GET(self):
        self.reply(f"api: {self.headers['Cookie']} from {self.headers['Host']}".encode())


threading.Thread(target=http.server.ThreadingHTTPServer(("127.0.0.1", 8000), Api).serve_forever, daemon=True).start()
http.server.ThreadingHTTPServer(("127.0.0.1", 3000), App).serve_forever()
