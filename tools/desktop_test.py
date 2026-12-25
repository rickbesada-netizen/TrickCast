"""Opens a desktop TrickCast without its window and checks that the TV remote is in it. Usage: desktop_test.py PROGRAM"""
import json, os, subprocess, sys, urllib.error, urllib.request

app = subprocess.Popen([os.path.abspath(sys.argv[1])], stdout=subprocess.PIPE, env={**os.environ, "TRICKCAST_NO_WINDOW": "1"}, text=True)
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
