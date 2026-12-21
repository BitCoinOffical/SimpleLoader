"""Integration test. Run with Python 3 and the path to a built video-services binary."""

import http.client
import json
import os
import socket
import sqlite3
import subprocess
import sys
import tempfile
import time
import urllib.parse
from pathlib import Path

collector = Path(__file__).resolve().parents[1] / "metrics" / "collector.py"
app = Path(sys.argv[1]).resolve()
with tempfile.TemporaryDirectory() as work:
    db = Path(work) / "errors.sqlite3"
    sock = str(Path(work) / "metrics.fifo")
    with socket.socket() as reserve:
        reserve.bind(("127.0.0.1", 0))
        port = reserve.getsockname()[1]
    env = dict(
        os.environ,
        PORT=str(port),
        EGRESS_PROXY_URL="http://127.0.0.1:9",
        SL_EVENT_PIPE=sock,
        SL_METRICS_FILE=str(db),
    )

    def request(method, path, **params):
        conn = http.client.HTTPConnection("127.0.0.1", port, timeout=4)
        try:
            conn.request(method, path + "?" + urllib.parse.urlencode(params))
            response = conn.getresponse()
            response.read()
            return response.status
        finally:
            conn.close()

    logger = subprocess.Popen([sys.executable, str(collector)], env=env, cwd=work)
    server = subprocess.Popen([str(app)], env=env, cwd=work)
    try:
        for i in range(100):
            try:
                if Path(sock).is_fifo() and request("GET", "/healthz") == 200:
                    break
            except OSError:
                pass
            time.sleep(0.05)
        else:
            raise RuntimeError("Test processes failed to start")
        assert request("GET", "/errors.sqlite3") == 404
        bad = "https://vk.ru/clips?tag=private-text"
        assert request("POST", "/api/v1/video/info", url=bad, **{"try": 2}) == 400
        assert request("GET", "/api/v1/video/download", url=bad, receipt="0" * 24) == 204
        assert request("POST", "/api/v1/video/info", url="https://rutube.ru/channel/123/?tag=private-text") == 400
        assert request("POST", "/api/v1/video/info", url="https://r2be.ru/?tag=private-text") == 400
        with open(sock, "wb") as sender:
            sender.writelines(
                json.dumps([site, "proxy", "dns", 403, 1]).encode() + b"\n"
                for site in ["Instagram", "private-text"]
            )
        time.sleep(0.7)
        assert db.stat().st_mode & 0o777 == 0o600
        with sqlite3.connect(db) as conn:
            rows = conn.execute(
                "select platform,operation,status,attempt from errors order by id"
            ).fetchall()
            assert rows == [
                ("VK", "Проверка ссылки", 400, 2),
                ("VK", "Скачивание", 400, 0),
                ("RUTUBE", "Проверка ссылки", 400, 0),
                ("RUTUBE", "Проверка ссылки", 400, 0),
                ("Instagram", "Прокси", 403, 1),
            ], rows
        assert b"private-text" not in db.read_bytes()
        subprocess.run([sys.executable, str(collector), "report"], env=env, check=True)
        logger.terminate()
        logger.wait(timeout=3)
        assert request("POST", "/api/v1/video/info", url=bad) == 400
        print("Metrics integration passed")
    finally:
        server.terminate()
        server.wait(timeout=15)
        logger.terminate()
        logger.wait(timeout=3)
