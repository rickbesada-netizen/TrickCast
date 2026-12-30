"""Opens a desktop TrickCast without its window and checks that the TV remote is in it. Usage: desktop_test.py PROGRAM"""
import http.server, json, os, subprocess, sys, threading, time, urllib.error, urllib.request

says = {"state": "live", "message": "", "link": ""}
class Website(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        self.send_response(200); self.end_headers(); self.wfile.write(json.dumps(says).encode())
    def log_message(self, *a): pass
website = http.server.HTTPServer(("127.0.0.1", 0), Website)
threading.Thread(target=website.serve_forever, daemon=True).start()
status = f"http://127.0.0.1:{website.server_port}/"

app = subprocess.Popen([os.path.abspath(sys.argv[1])], stdout=subprocess.PIPE, env={**os.environ, "TRICKCAST_NO_WINDOW": "1", "TRICKCAST_STATUS": status}, text=True)
try:
    base, token = app.stdout.readline().strip().split("/#")
    assert b'id="remote"' in urllib.request.urlopen(base + "/").read(), "no way to the remote"
    assert b"Touchpad" in urllib.request.urlopen(base + "/remote/").read(), "no remote"
    state = json.loads(urllib.request.urlopen(f"{base}/remote/state?t={token}").readline().decode()[6:])
    assert state["phase"] == "" and state["canShare"], state
    for path in ("/remote/state", "/remote/state?t=wrong"):
        try:
            urllib.request.urlopen(base + path); sys.exit(path + " is open to anyone")
        except urllib.error.HTTPError as e:
            assert e.code == 403, e
    print("ok: the remote is there, for this computer only")
finally:
    app.kill()

def ended(address):
    """Opens it, and waits until it says what is wanted."""
    app = subprocess.Popen([os.path.abspath(sys.argv[1])], stdout=subprocess.PIPE, env={**os.environ, "TRICKCAST_NO_WINDOW": "1", "TRICKCAST_STATUS": address}, text=True)
    try:
        base, token = app.stdout.readline().strip().split("/#")
        time.sleep(3)
        state = json.loads(urllib.request.urlopen(f"{base}/state?t={token}").readline().decode()[6:])
        try:
            urllib.request.urlopen(f"{base}/remote/state?t={token}"); remote = True
        except urllib.error.HTTPError as e:
            assert e.code == 410, e
            remote = False
        assert remote != state["ended"], state
        return state["ended"], state["endedNote"]
    finally:
        app.kill(); app.wait()

says.update(state="ended", message="Bye")
assert ended(status) == (True, "Bye")
assert ended("http://127.0.0.1:9/") == (True, "Bye"), "being offline brought it back"
says.update(state="live", message="")
assert ended(status) == (False, "")
print("ok: the owner can end it and bring it back")
