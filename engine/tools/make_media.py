"""Encodes a test pattern the way the phone would, for cmd/trickcast-try: each
unit is a kind byte (0 delta, 1 key, 2 config), a 32-bit length, and the data."""
import re, struct, subprocess, sys
from pathlib import Path

out = Path(sys.argv[1]); out.mkdir(parents=True, exist_ok=True)
SRC = ["-f", "lavfi", "-i", "testsrc2=size=1280x720:rate=30", "-t", "10"]

def ff(*args): return subprocess.run(["ffmpeg", "-v", "error", *args, "-"], check=True, stdout=subprocess.PIPE).stdout
def save(name, units):
    (out / name).write_bytes(b"".join(struct.pack(">BI", k, len(d)) + d for k, d in units)); print(name, len(units))

raw = ff(*SRC, "-c:v", "libx264", "-profile:v", "baseline", "-pix_fmt", "yuv420p", "-preset", "veryfast", "-tune", "zerolatency",
         "-b:v", "4M", "-g", "30", "-x264-params", "aud=1:sliced-threads=0", "-f", "h264")
units, config = [], None
for au in re.split(rb"\x00\x00\x00\x01\x09.", raw, flags=re.S)[1:]:
    nals = [n for n in re.split(rb"\x00{0,1}\x00\x00\x01", au) if n]
    sets = b"".join(b"\0\0\0\1" + n for n in nals if n[0] & 31 in (7, 8))
    body = b"".join(b"\0\0\0\1" + n for n in nals if n[0] & 31 in (1, 5))
    if sets and config is None:
        config = sets; units.append((2, sets))
    units.append((1 if any(n[0] & 31 == 5 for n in nals) else 0, body))
save("h264.bin", units)

raw, units, pos = ff(*SRC, "-c:v", "libvpx", "-deadline", "realtime", "-cpu-used", "8", "-b:v", "4M", "-g", "60", "-auto-alt-ref", "0", "-f", "ivf"), [], 32
while pos + 12 <= len(raw):
    n = struct.unpack_from("<I", raw, pos)[0]; d = raw[pos + 12:pos + 12 + n]; pos += 12 + n
    units.append((0 if d[0] & 1 else 1, d))
save("vp8.bin", units)

raw, units, pos, packet = ff("-f", "lavfi", "-i", "sine=440:sample_rate=48000", "-t", "10", "-ac", "2", "-c:a", "libopus", "-b:a", "128k", "-f", "ogg"), [], 0, b""
while pos + 27 <= len(raw):
    lacing = raw[pos + 27:pos + 27 + raw[pos + 26]]; pos += 27 + len(lacing)
    for n in lacing:
        packet += raw[pos:pos + n]; pos += n
        if n < 255:
            if not packet.startswith((b"OpusHead", b"OpusTags")): units.append((0, packet))
            packet = b""
save("opus.bin", units)
