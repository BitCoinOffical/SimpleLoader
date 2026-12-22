"""Run inside a disposable API container, never inside the live process."""
import http.client
import json
import math
import os
import re
import subprocess
import sys
import time
import urllib.parse

PORT = 18081
LIMIT = 48 * 1024 * 1024


def request(path, source, **params):
    url = "/api/v1/video/" + path + "?" + urllib.parse.urlencode(
        {"url": source, "try": 0, **params}
    )
    conn = http.client.HTTPConnection("127.0.0.1", PORT, timeout=75)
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


def check(source):
    info = request("info", source)
    duration = float(info.get("duration") or 0)
    if not info.get("title") or info.get("is_live") or not math.isfinite(duration) or not 6 <= duration <= 60:
        raise RuntimeError("для проверки нужен обычный короткий ролик от 6 до 60 секунд")
    print(f"  Метаданные: {duration:.2f} с, форматов: {len(info.get('formats') or [])}")
    for action, mode, cut in [
        ("download", "video", False), ("download", "audio", False),
        ("download", "video", True), ("download", "audio", True),
        ("preview", "video", True), ("preview", "audio", True),
    ]:
        opts = {"mode": mode, "delivery": "stream"}
        if cut:
            opts.update(start=0, end=5)
        label = f"{action} {mode} " + ("0–5 с" if cut else "целиком")
        print(" ", label, end=" ", flush=True)
        data = request(action, source, **opts)
        if mode == "video" and data[4:8] != b"ftyp":
            raise RuntimeError("отсутствует заголовок MP4")
        if mode == "audio" and not (data.startswith(b"ID3") or data[:1] == b"\\xff"):
            raise RuntimeError("отсутствует заголовок MP3")
        times = [f"{t}={decode(data, t, 5 if cut else duration):.2f}" for t in ("va" if mode == "video" else "a")]
        print("OK", len(data), "байт", *times)
        del data


def start(api):
    for _ in range(80):
        if api.poll() is not None:
            break
        conn = http.client.HTTPConnection("127.0.0.1", PORT, timeout=1)
        try:
            conn.request("GET", "/healthz")
            if conn.getresponse().status == 200 and api.poll() is None:
                return
        except OSError:
            pass
        finally:
            conn.close()
        time.sleep(0.1)
    raise RuntimeError("тестовый API не запустился")


def main():
    video_id = sys.argv[1] if len(sys.argv) > 1 else "jNQXAC9IVRw"
    if not re.fullmatch(r"[a-zA-Z0-9_-]{11}", video_id):
        raise SystemExit("Укажите только ID ролика из 11 символов")
    source = "https://www.youtube.com/watch?v=" + video_id
    for profile in ("session",):
        print("Профиль", profile, flush=True)
        # Only this private test process gets a larger burst for the seven calls.
        env = dict(os.environ, PORT=str(PORT), SL_YOUTUBE_SESSION="1", RATE_LIMIT_BURST="10")
        with subprocess.Popen(["./video-main"], env=env, stdin=subprocess.DEVNULL,
                              stdout=subprocess.DEVNULL) as api:
            try:
                start(api)
                check(source)
            except RuntimeError as error:
                print("ОШИБКА", error)
            except (OSError, ValueError, http.client.HTTPException, subprocess.TimeoutExpired) as error:
                print("ОШИБКА", type(error).__name__)
            else:
                print(f"PASS YouTube session", flush=True)
                return 0
            finally:
                api.terminate()
                try:
                    api.wait(timeout=12)
                except subprocess.TimeoutExpired:
                    api.kill()
        time.sleep(2)
    print("FAIL: тест сессии не пройден. Рабочий сайт не изменён.")
    return 1


if __name__ == "__main__":
    sys.exit(main())
