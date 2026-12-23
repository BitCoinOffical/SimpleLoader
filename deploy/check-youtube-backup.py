"""Smoke test for the running API. One info request and one download."""
import http.client
import json
import math
import os
import re
import subprocess
import sys
import time
import urllib.parse

PORT = int(os.getenv("PORT", "8080"))
LIMIT = 48 * 1024 * 1024


def request(path, source, **params):
    url = "/api/v1/video/" + path + "?" + urllib.parse.urlencode(
        {"url": source, "try": 0, **params}
    )
    conn = http.client.HTTPConnection("127.0.0.1", PORT, timeout=145)
    try:
        conn.request("POST" if path == "info" else "GET", url)
        response = conn.getresponse()
        if response.status != 200:
            code = ""
            try:
                payload = json.loads(response.read(4096))
                if payload.get("code") == "youtube_access_denied":
                    code = " youtube_access_denied"
            except (ValueError, AttributeError):
                pass
            raise RuntimeError(f"{path}: HTTP {response.status}{code}")
        data = response.read(LIMIT + 1)
        if not data or len(data) > LIMIT:
            raise RuntimeError(f"{path}: пустой ответ или превышен лимит 48 МиБ")
        if path == "info":
            return json.loads(data)
        return data
    finally:
        conn.close()


def decode(data, track, expected):
    # Decode each track separately. A long soundtrack must not mask short video.
    check = subprocess.run(
        ["ffmpeg", "-nostdin", "-v", "error", "-xerror", "-abort_on", "empty_output",
         "-threads", "1", "-filter_threads", "1", "-progress", "pipe:1",
         "-protocol_whitelist", "pipe", "-i", "pipe:0", "-map", f"0:{track}:0",
         "-threads", "1", "-f", "null", "-"],
        input=data, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=50,
    )
    result = dict(line.split("=", 1) for line in check.stdout.decode().splitlines() if "=" in line)
    value = result.get("out_time_us", "")
    if check.returncode or result.get("progress") != "end" or not value.isdigit():
        raise RuntimeError(f"не удалось декодировать дорожку {track}")
    actual = int(value) / 1e6
    if actual <= 0 or abs(actual - expected) > 1.0:
        raise RuntimeError(f"дорожка {track}: {actual:.2f} с вместо {expected:.2f} с")
    return actual



if os.getenv("SL_WEBDOWNLOADER") != "1":
    sys.exit("SL_WEBDOWNLOADER выключен")
source = "https://www.youtube.com/watch?v=jNQXAC9IVRw"
try:
    info = request("info", source)
    provider = "WebDownloader" if any(str(f.get("format_id", "")).startswith("wd") for f in info.get("formats", [])) else "yt-dlp"
    print("Источник:", provider, flush=True)
    data = request("download", source, mode="video", delivery="stream", ext="mp4")
    video, audio = [decode(data, track, 19) for track in "va"]
    print(f"PASS YouTube {provider} {len(data)} байт видео {video:.2f} с, звук {audio:.2f} с")
except (RuntimeError, ValueError, OSError, http.client.HTTPException, subprocess.TimeoutExpired) as exc:
    sys.exit(str(exc) if isinstance(exc, RuntimeError) else type(exc).__name__)
