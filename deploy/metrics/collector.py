"""Private, network-free error journal. No HTTP or remote query interface."""

import json
import os
import select
import signal
import sqlite3
import sys
import time

DB = os.getenv("SL_METRICS_FILE", "/data/errors.sqlite3")
PIPE = os.getenv("SL_EVENT_PIPE", "/events/metrics.fifo")
PLATFORMS = {"VK", "RUTUBE", "Instagram", "YouTube", "TikTok", "Pinterest", "Twitch", "other"}
ACTIONS = {
    "info": "Проверка ссылки",
    "download": "Скачивание",
    "preview": "Предпросмотр",
    "download-all": "Архив ZIP",
    "item": "Элемент ZIP",
    "proxy": "Прокси",
}
REASONS = {
    "dns": "DNS не вернул допустимый адрес",
    "domain": "Домен не разрешён",
    "connect": "Не удалось подключиться к источнику",
    "denied": "Нет доступа к материалу",
    "cancelled": "Соединение с клиентом закрыто",
    "audio": "Нет аудиодорожки",
    "timeout": "Время ожидания истекло",
    "interrupted": "Обрыв после начала передачи",
    "request": "Неверные параметры запроса",
    "upstream": "Источник не отдал данные",
    "limit": "Сработал лимит запросов",
    "internal": "Внутренняя ошибка",
    "partial": "Ошибка файла в архиве",
    "retry": "Повтор до начала передачи",
}


def decode(data):
    try:
        site, action, reason, status, attempt = json.loads(data)
        if (
            site in PLATFORMS
            and action in ACTIONS
            and reason in REASONS
            and type(status) is int
            and 400 <= status <= 599
            and type(attempt) is int
            and 0 <= attempt <= 2
        ):
            return site, ACTIONS[action], REASONS[reason], status, attempt
    except (TypeError, ValueError, UnicodeError, RecursionError):
        pass
    return None


def purge(db):
    db.execute("DELETE FROM errors WHERE time_utc < datetime('now','-30 days')")
    db.execute("DELETE FROM errors WHERE id <= (SELECT MAX(id)-50000 FROM errors)")


def run():
    stopping = False

    def stop(signum, frame):
        nonlocal stopping
        stopping = True

    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)
    os.umask(0o077)
    db = sqlite3.connect(DB)
    db.execute("PRAGMA max_page_count=6144")
    db.execute("PRAGMA cache_size=-512")
    db.execute("""CREATE TABLE IF NOT EXISTS errors(
        id INTEGER PRIMARY KEY, time_utc TEXT DEFAULT CURRENT_TIMESTAMP,
        platform TEXT, operation TEXT, message TEXT, status INTEGER, attempt INTEGER)""")
    db.execute("""CREATE VIEW IF NOT EXISTS summary AS SELECT date(time_utc) AS day_utc,
        platform,operation,message,status,count(*) AS events FROM errors
        GROUP BY day_utc,platform,operation,message,status""")
    with db:
        purge(db)
    if os.path.exists(PIPE):
        os.unlink(PIPE)
    os.mkfifo(PIPE, 0o600)
    # O_RDWR keeps the read end alive between short-lived writers on Linux.
    fd = os.open(PIPE, os.O_RDWR | os.O_NONBLOCK)
    try:
        pending = []
        partial = b""
        last = cleaned = time.monotonic()
        while True:
            if select.select([fd], [], [], 0.25)[0]:
                lines = (partial + os.read(fd, 8192)).split(b"\n")
                partial = lines.pop()
                if len(partial) > 512:
                    partial = b""
                for line in lines:
                    row = decode(line)
                    if row:
                        pending.append(row)
            now = time.monotonic()
            if (
                stopping
                or len(pending) >= 64
                or (pending and now - last >= 0.25)
                or now - cleaned >= 3600
            ):
                with db:
                    if pending:
                        db.executemany(
                            "INSERT INTO errors(platform,operation,message,status,attempt) VALUES(?,?,?,?,?)",
                            pending,
                        )
                        db.execute(
                            "DELETE FROM errors WHERE id <= (SELECT MAX(id)-50000 FROM errors)"
                        )
                    if now - cleaned >= 3600:
                        purge(db)
                        cleaned = now
                last = now
                pending.clear()
            if stopping:
                break
    finally:
        os.close(fd)
        db.close()
        os.unlink(PIPE)


def report():
    db = sqlite3.connect("file:" + DB + "?mode=ro", uri=True)
    print("Последние события • UTC / сервис / операция / сообщение / код / номер повтора")
    for row in db.execute(
        "SELECT time_utc,platform,operation,message,status,attempt FROM errors ORDER BY id DESC LIMIT 40"
    ):
        print(" | ".join(map(str, row)))
    print("События за 24 часа • сервис / операция / сообщение / код / количество")
    for row in db.execute("""SELECT platform,operation,message,status,count(*) FROM errors
            WHERE time_utc >= datetime('now','-1 day') GROUP BY 1,2,3,4 ORDER BY 5 DESC"""):
        print(" | ".join(map(str, row)))


if __name__ == "__main__":
    if sys.argv[1:] == ["report"]:
        report()
    else:
        run()
