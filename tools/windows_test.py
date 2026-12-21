"""Runs TrickCast.exe on this computer against a simulated AirPlay TV, by the same
requests its window makes. Usage: windows_test.py TrickCast.exe receiver.exe"""
import json, os, re, subprocess, sys, time, urllib.request

app_path, tv_path = map(os.path.abspath, sys.argv[1:])
tv_log = open("receiver.log", "w+")
tv = subprocess.Popen([tv_path, "-listen", "127.0.0.1:7000", "-profile", "modern", "-auth", "pin", "-code", "1234", "-decode=false", "-stats-interval", "1s"],
                      stdout=tv_log, stderr=subprocess.STDOUT)
app = subprocess.Popen([app_path], stdout=subprocess.PIPE, env={**os.environ, "TRICKCAST_NO_WINDOW": "1"}, text=True)
base, token = app.stdout.readline().strip().split("/#")
events = urllib.request.urlopen(f"{base}/state?t={token}")

def do(what, **more):
    urllib.request.urlopen(f"{base}/do?t={token}", json.dumps({"do": what, **more}).encode()).read()

def until(what, test, seconds=25):
    end = time.time() + seconds
    while time.time() < end:
        line = events.readline().decode()
        if line.startswith("data: "):
            state = json.loads(line[6:])
            if test(state): print("ok:", what, state["picture"], "sound" if state["sound"] else "no sound", state["note"], state["error"]); return state
    sys.exit(f"never {what}: {state}")

def counts():
    for _ in range(50):
        text = open("receiver.log").read()
        if "audio=" in text: break
        time.sleep(0.2)
    return [int(re.findall(name + r"=(\d+)", text)[-1]) for name in ("video_decrypted", "video_crypto_errors", "audio")]

failed = False
try:
    device = {"kind": "airplay", "name": "Test TV", "host": "127.0.0.1", "port": 7000}
    for round in range(3):
        do("mirror", device=device)
        if round == 0:
            until("asked for the code", lambda s: s["codeNeeded"] == "pin"); do("code", text="1234")
        until("mirroring", lambda s: s["phase"] == "live" and s["picture"])
        before = counts()[0]; time.sleep(6); video, errors, audio = counts()
        print("the TV has", video - before, "more frames,", errors, "errors,", audio, "sound packets")
        if video - before < 60 or errors: failed = True
        do("stop"); until("stopped", lambda s: s["phase"] == "idle" and not s["error"])
    do("mirror", device={"kind": "browser", "name": "Any web browser"})
    state = until("showing an address", lambda s: s["phase"] == "live" and s["address"])
    page = urllib.request.urlopen(state["address"]).read().decode()
    if "6-digit code" not in page: failed = True
    events.close(); app.wait(20); print("ok: closed with its window")
finally:
    app.kill(); tv.kill()
    log = os.path.join(os.environ.get("APPDATA", ""), "TrickCast", "log.txt")
    if os.path.exists(log): print("--- log"); print(open(log, errors="replace").read()[-4000:])
sys.exit(failed)
