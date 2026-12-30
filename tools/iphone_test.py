"""Uses the iPhone app on a simulated iPhone: opens its pages, and sends a made-up screen to a simulated AirPlay TV and to a
browser. A simulated iPhone cannot broadcast, so SampleHandler.swift itself is only built. Usage: iphone_test.py RECEIVER"""
import base64, json, os, re, socket, subprocess, sys, tempfile, time, urllib.request

APP = "app.trickcast.remote"
def run(*a, **k): return subprocess.run(a, check=True, **k)
def out(*a): return subprocess.run(a, check=True, capture_output=True, text=True).stdout

run("xcodebuild", "-project", "TrickCast.xcodeproj", "-target", "TrickCast", "-configuration", "Debug", "-sdk", "iphonesimulator", f"SYMROOT={os.getcwd()}/ios/build",
    "CODE_SIGNING_ALLOWED=NO", "ONLY_ACTIVE_ARCH=YES", "-quiet", cwd="ios")
phones = [d for l in json.loads(out("xcrun", "simctl", "list", "devices", "available", "-j"))["devices"].values() for d in l]
phone = next(d["udid"] for d in phones if "iPhone" in d["name"])
run("xcrun", "simctl", "boot", phone); run("xcrun", "simctl", "bootstatus", phone)
run("xcrun", "simctl", "install", phone, "ios/build/Debug-iphonesimulator/TrickCast.app")
failed = []

def shot(name):
    run("xcrun", "simctl", "io", phone, "screenshot", name + ".png", capture_output=True)
    run("sips", "-Z", "900", "-s", "format", "jpeg", "-s", "formatOptions", "60", name + ".png", "--out", name + ".jpg", capture_output=True)
    print(f"SHOT {name}.png {base64.b64encode(open(name + '.jpg', 'rb').read()).decode()}", flush=True)

def running(): return APP in out("xcrun", "simctl", "spawn", phone, "launchctl", "list")
def close():
    subprocess.run(["xcrun", "simctl", "terminate", phone, APP], capture_output=True); time.sleep(1)

for page in ("home", "device", "start", "live", "settings", "second", "add", "remote"):
    run("xcrun", "simctl", "launch", phone, APP, *([] if page == "home" else ["-page", page]), capture_output=True)
    time.sleep(25 if page in ("home", "remote") else 18)
    shot("iphone-" + page)
    if not running(): failed.append(f"it closed by itself on {page}")
    close()

class Cast:
    """The app, sending its made-up screen; `says` waits for a line it prints."""
    def __init__(self, *args):
        self.log = open(tempfile.mktemp(), "w+")
        self.app = subprocess.Popen(["xcrun", "simctl", "launch", "--console-pty", phone, APP, "-cast", *args], stdout=self.log, stderr=subprocess.STDOUT)
    def text(self): return open(self.log.name, errors="replace").read()
    def says(self, pattern, patience=40):
        end = time.time() + patience
        while time.time() < end:
            if m := re.search(pattern, self.text()): return m
            time.sleep(0.5)
        failed.append("never said " + pattern); return None
    def stop(self):
        print("\n".join(self.text().splitlines()[-12:]), flush=True); close(); self.app.kill()

tv = subprocess.Popen([sys.argv[1], "-listen", "0.0.0.0:7000", "-profile", "modern", "-auth", "pin", "-code", "1234", "-decode=false", "-name", "Test TV", "-stats-interval", "1s"],
                      stdout=open("receiver.log", "w"), stderr=subprocess.STDOUT)
time.sleep(1)
def count(name): return int((re.findall(name + r"=(\d+)", open("receiver.log").read()) or [0])[-1])
cast = Cast("airplay")
for kind in ("opus", "pcm"):
    m = cast.says(rf"SELFTEST {kind} blocks=(\d+) bytes=(\d+)")
    if m and int(m[1]) < 40: failed.append(f"{kind} sound is not made")
if cast.says(r"phase=live .*sound=true picture=\d+p"):
    before = count("video_decrypted"); time.sleep(8)
    print("the TV has", count("video_decrypted") - before, "more frames,", count("video_crypto_errors"), "errors,", count("audio"), "sound packets")
    if count("video_decrypted") - before < 80 or count("video_crypto_errors") or not count("audio"): failed.append("AirPlay does not get through")
    shot("iphone-casting")
cast.stop(); tv.kill()
print("\n".join(open("receiver.log").read().splitlines()[-6:]))

def watch(code, name):
    """Joins as a browser does and saves the header and first frame, which together are an MP4."""
    token = urllib.request.urlopen("http://127.0.0.1:8080/code", code.encode()).read().decode()
    s = socket.create_connection(("127.0.0.1", 8080), 10)
    s.sendall(f"GET /live?t={token} HTTP/1.1\r\nHost: x\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n".encode())
    f = s.makefile("rb")
    while f.readline() != b"\r\n": pass
    film, parts = b"", 0
    while parts < 2:
        head = f.read(2); size = head[1] & 127
        if size == 126: size = int.from_bytes(f.read(2), "big")
        elif size == 127: size = int.from_bytes(f.read(8), "big")
        body = f.read(size)
        if head[0] & 15 == 2: film += body; parts += 1
    s.close()
    open(name + ".mp4", "wb").write(film)
    return json.loads(out("swift", "tools/colours.swift", name + ".mp4"))

def like(c, want): return all(abs(a - b) < 60 for a, b in zip(c, want))
RED, GREEN, BLUE, BLACK = (255, 0, 0), (0, 255, 0), (0, 0, 255), (0, 0, 0)
# The phone's picture is 1920x886: whole, it leaves 97 black above; filling, it loses about 208 of its sides, so the 172 of red.
WHOLE = {"top": BLACK, "left": RED, "right": RED, "middle": GREEN, "upper": BLUE, "bottom": BLACK}
for name, args, want in (("whole", ["-still"], WHOLE), ("moving", [], WHOLE),
                         ("filled", ["-fill"], {"top": BLUE, "left": GREEN, "right": GREEN, "middle": GREEN, "bottom": GREEN})):
    cast = Cast("browser", *args)
    m = cast.says(r"phase=live code=(\d{6})")
    if m:
        time.sleep(12) # by now the still one gets no more pictures from the phone
        try:
            seen = watch(m[1], name)
            print(name, seen)
            failed += [f"{name}: {place} is {seen[place]}" for place, colour in want.items() if not like(seen[place], colour)]
        except Exception as e: failed.append(f"{name}: {e!r}")
    cast.stop()
print("FAILED: " + "; ".join(failed) if failed else "ok: the iPhone app")
sys.exit(bool(failed))
