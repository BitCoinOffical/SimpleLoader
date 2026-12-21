#!/bin/sh
# Run from the Compose directory. Downloads only the requested audio interval
# through the deployed Go API. Decoded samples are discarded immediately.
set -eu
docker compose exec -T video-services python - "${1:-https://www.twitch.tv/videos/2958653117}" "${2:-0}" "${3:-2866}" <<'PY'
import http.client
import subprocess
import sys
import time
import urllib.parse

source, start, end = sys.argv[1:]
expected = float(end) - float(start)
params = urllib.parse.urlencode(dict(url=source, mode="audio", start=start,
                                    end=end, delivery="stream"))
client = http.client.HTTPConnection("127.0.0.1", 8080, timeout=225)
begin = time.monotonic()
client.request("GET", "/api/v1/video/download?" + params)
res = client.getresponse()
if res.status != 200 or res.getheader("Content-Type") != "audio/mpeg":
    raise SystemExit(f"Unexpected API response (HTTP {res.status})")
print(f"Headers after {time.monotonic()-begin:.1f} s", flush=True)
total = 0
with subprocess.Popen([
    "ffmpeg", "-v", "error", "-xerror", "-nostats", "-progress", "pipe:1",
    "-stats_period", "900", "-f", "mp3", "-i", "pipe:0", "-f", "null", "-"
], stdin=subprocess.PIPE, stdout=subprocess.PIPE) as decoder:
    try:
        while chunk := res.read(65536):
            decoder.stdin.write(chunk)
            total += len(chunk)
            if total % (4 << 20) == 0:
                print(f"{total >> 20} MiB", flush=True)
    finally:
        client.close()
        decoder.stdin.close()
    progress = decoder.stdout.read().decode().splitlines()
    if decoder.wait() != 0:
        raise SystemExit("MP3 decoding failed")
times = [int(x[12:]) for x in progress if x.startswith("out_time_us=") and x[12:].isdigit()]
actual = times[-1] / 1e6 if times else 0
print(f"EOF: {total} bytes, decoded {actual:.3f} s, expected {expected:.3f} s")
if not actual or abs(actual - expected) > 0.5:
    raise SystemExit("Unexpected MP3 duration")
print("OK")
PY
