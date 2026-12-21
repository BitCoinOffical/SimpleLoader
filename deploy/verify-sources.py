"""Read complete media through the local API and decode it in one pass."""

import http.client
import json
import os
import subprocess
import sys
import time
import urllib.parse

PORT = int(os.getenv("PORT", "8080"))
SOURCES = sys.argv[1:] or [
    "https://vkvideo.ru/video-179281441_456240013",
    "https://vk.ru/clip-128776180_456257020?c=1",
    "https://www.instagram.com/reel/DgKjJgEpYsr/",
    "https://rutube.ru/video/3eac3b4561676c17df9132a9a1e62e3e/",
]


def request(source, action, attempt=0, **params):
    connection = http.client.HTTPConnection("127.0.0.1", PORT, timeout=220)
    try:
        query = urllib.parse.urlencode({"url": source, "try": attempt, **params})
        connection.request(
            "POST" if action == "info" else "GET", "/api/v1/video/" + action + "?" + query
        )
        response = connection.getresponse()
        if response.status != 200:
            try:
                code = json.loads(response.read(4096)).get("code", "")
            except (ValueError, AttributeError):
                code = ""
            if (
                (response.status in (408, 429) or response.status >= 500)
                and code != "vk_access_denied"
                and attempt < 2
            ):
                wait = int(response.getheader("Retry-After", "0"))
                connection.close()
                print(f"HTTP {response.status}, попытка {attempt + 2}/3", flush=True)
                time.sleep(max(wait, [2, 5][attempt]))
                return request(source, action, attempt + 1, **params)
            raise RuntimeError(f"HTTP {response.status} {code}")
        if action == "info":
            return float(json.load(response).get("duration") or 0)
        audio = params["mode"] == "audio"
        maps = ["-map", "0:a:0"] if audio else ["-map", "0:v:0", "-map", "0:a:0?"]
        with subprocess.Popen(
            [
                "ffmpeg",
                "-v",
                "error",
                "-xerror",
                "-nostats",
                "-threads",
                "1",
                "-filter_threads",
                "1",
                "-progress",
                "pipe:1",
                "-stats_period",
                "10",
                "-i",
                "pipe:0",
                *maps,
                "-threads",
                "1",
                "-f",
                "null",
                "-",
            ],
            stdin=subprocess.PIPE,
            stdout=subprocess.PIPE,
        ) as ff:
            # Drain progress in parallel so long sources cannot fill the pipe.
            from threading import Thread

            progress = {}

            def read_progress():
                for line in ff.stdout:
                    key, _, value = line.strip().partition(b"=")
                    progress[key] = value

            reader = Thread(target=read_progress, daemon=True)
            reader.start()
            size = 0
            try:
                while data := response.read(128 << 10):
                    size += len(data)
                    ff.stdin.write(data)
                ff.stdin.close()
                ff.wait(timeout=45)
                reader.join(timeout=3)
            finally:
                if ff.poll() is None:
                    ff.kill()
            seconds = int(progress.get(b"out_time_us", b"0")) / 1e6
            if ff.returncode or not size or seconds <= 0 or progress.get(b"progress") != b"end":
                raise RuntimeError("неполный поток или ошибка FFmpeg")
            return size, seconds
    finally:
        connection.close()


def check():
    failed = False
    for number, source in enumerate(SOURCES, 1):
        host = urllib.parse.urlsplit(source).hostname
        print(number, host, flush=True)
        try:
            duration = request(source, "info")
            print("Длительность по метаданным, с", duration, flush=True)
        except Exception as error:
            print("Ошибка метаданных", type(error).__name__, str(error)[:150], flush=True)
            failed = True
            if str(error).startswith(("HTTP 403 ", "HTTP 404 ", "HTTP 502 vk_access_denied")):
                continue
            duration = 0
        for action, cut in [("download", False), ("download", True), ("preview", True)]:
            if cut and duration < 1:
                failed = True
                print("Фрагменты недоступны без длительности", flush=True)
                break
            for mode in ("video", "audio"):
                args = dict(mode=mode, delivery="stream")
                if cut:
                    args.update(start=2 if duration >= 10 else 0, end=min(int(duration), 10))
                expected = args["end"] - args["start"] if cut else duration
                label = f"{action} {mode} {'фрагмент' if cut else 'целиком'}"
                try:
                    size, seconds = request(source, action, **args)
                    if (cut and host in {"r2be.ru", "rutube.ru", "m.rutube.ru", "www.rutube.ru"}
                            and args["end"] < duration and abs(seconds - expected) > 0.25):
                        raise ValueError(f"длительность отрывка {seconds:.2f} с вместо {expected} с")
                    if seconds + max(1.0, expected * 0.01) < expected:
                        raise ValueError(f"получено только {seconds:.2f} с из {expected} с")
                    print(label, "OK", size, "байт", round(seconds, 3), "с", flush=True)
                except Exception as error:
                    failed = True
                    print(label, "ОШИБКА", type(error).__name__, str(error)[:150], flush=True)
    return int(failed)


if __name__ == "__main__":
    sys.exit(check())
