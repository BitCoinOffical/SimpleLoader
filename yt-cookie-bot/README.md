# Отдельный сервис `yt-cookie-bot` для SimpleLoader

Сервис на Go (`chromedp`) открывает YouTube с сохранённым профилем Chrome/Chromium, фильтрует cookies YouTube и атомарно записывает их в Netscape-формате (`youtube.txt`), совместимом с `backend/youtube_session.py` (`cookie_file()` проверяет размер <= 128 KiB, права `0600`/`0400` и домены `youtube.*`).

## 1. Первый вход в аккаунт (локально)
Google обычно блокирует логин в headless-контейнере. Сделайте первый вход на ПК:

```bash
cd yt-cookie-bot
go run . -headless=false -once -login-wait=90s -user-data-dir=./chrome-profile -output-netscape=./out/youtube.txt
```

Авторизуйтесь в открывшемся окне Chrome до завершения ожидания.

## 2. Запуск сервиса
- **Через Docker Compose** (из корня `simple-loader`):
  ```bash
  docker compose -f docker-compose.yaml -f deploy/session.compose.yaml -f deploy/cookie-bot.compose.yaml up -d --build
  ```
- **Режим приёмника на VPS + отправка с ПК**:
  На VPS запустите бота с `-listen-addr=:8090 -auth-token=<SECRET> -output-netscape=/etc/simpleloader/youtube.txt`, а с ПК отправляйте по HTTPS на `POST /api/v1/youtube/cookies`.

## 3. Важные нюансы `SimpleLoader`
- `backend/youtube_session.py` ожидает файл на `/run/secrets/youtube.txt` с `mode & 0o077 == 0` и владельцем `10001:10001` (см. `deploy/session.md` и `deploy/session.compose.yaml`).
- При обновлении `youtube.txt` на хосте для `video-services` в `deploy/session.compose.yaml` может потребоваться пересоздание контейнера (`docker compose ... up -d --force-recreate --wait video-services`), если используется bind-mount файла.
