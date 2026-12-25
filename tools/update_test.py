"""Has an older desktop TrickCast find, install and restart into a newer one, from a pretend download page.
Usage: update_test.py PLATFORM OLD NEWER_DOWNLOAD NEWER_BUILD   (OLD is the program, or the .app on a Mac)"""
import functools, http.server, json, os, shutil, subprocess, sys, tempfile, threading, time, urllib.request

platform, old, download, build = sys.argv[1:]
build = int(build)
pages, home = tempfile.mkdtemp(), tempfile.mkdtemp()
shutil.copy(download, pages)
subprocess.check_call([sys.executable, os.path.join(os.path.dirname(__file__), "describe_update.py"), platform, os.path.join(pages, os.path.basename(download)), pages, str(build)])
server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), functools.partial(http.server.SimpleHTTPRequestHandler, directory=pages))
threading.Thread(target=server.serve_forever, daemon=True).start()
installed = os.path.join(home, os.path.basename(old))
if os.path.isdir(old): subprocess.check_call(["ditto", old, installed]); program = installed + "/Contents/MacOS/TrickCast"
else: shutil.copy(old, installed); program = installed
app = subprocess.Popen([program], stdout=subprocess.PIPE, text=True,
                       env={**os.environ, "TRICKCAST_NO_WINDOW": "1", "TRICKCAST_UPDATES": f"http://127.0.0.1:{server.server_port}/"})
base, token = app.stdout.readline().strip().split("/#")

def until(what, test, seconds=60):
    end, state = time.time() + seconds, None
    while time.time() < end:
        try:
            with urllib.request.urlopen(f"{base}/state?t={token}", timeout=5) as page:
                state = json.loads(page.readline().decode()[6:])
            if test(state): print("ok:", what, state["version"], state["update"]); return state
        except OSError: pass  # between the old one and the new one
        time.sleep(0.5)
    sys.exit(f"never {what}: {state}")

before = until("found the update by itself", lambda s: s["update"]["phase"] == "available")
assert before["build"] < build, before
urllib.request.urlopen(f"{base}/do?t={token}", b'{"do":"update"}').read()
until("came back as the new one, at the same address", lambda s: s["build"] == build)
assert app.wait(20) == 0
until("knows it is the newest", lambda s: s["update"]["phase"] == "none")
for _ in range(20):
    if os.listdir(home) == [os.path.basename(old)]: break
    time.sleep(1)
else: sys.exit(f"left behind: {os.listdir(home)}")
print("ok: nothing left behind")  # and with nobody looking at it, the new one closes by itself
