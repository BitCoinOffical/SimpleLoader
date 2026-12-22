# Отдельная сессия YouTube

Сначала проверьте временный API. Только после PASS примените изменения в чистой локальной копии bdc3fdb из корня проекта.

    bash ~/Downloads/simpleloader-session.sh --patch > /tmp/simpleloader-session.patch
    git apply --check /tmp/simpleloader-session.patch && git apply /tmp/simpleloader-session.patch

Проверьте изменения, закоммитьте только файлы патча и отправьте в GitHub. Cookies не добавляйте в проект. Сессия общая для запросов посетителей, может истечь или привести к блокировке аккаунта. Используйте отдельный аккаунт без личных данных и только разрешённый контент. Ограничения публичности зависят от метаданных источника.

После проверки и публикации изменений передайте с ПК файл только с cookies YouTube.

    /usr/bin/ssh -T root@45.142.212.90 'set -e; umask 077; install -d -m 700 /etc/simpleloader; f=$(mktemp /etc/simpleloader/session.XXXXXX); cat > "$f"; test -s "$f"; chmod 400 "$f"; chown 10001:10001 "$f"; mv -f "$f" /etc/simpleloader/youtube.txt' < ~/Downloads/cookies.txt

На VPS в /opt/simple-loader выполните

    git pull --ff-only && docker compose -f docker-compose.yaml -f deploy/session.compose.yaml up -d --build --no-deps --force-recreate --wait video-services

Проверьте скачивание с сайта. При последующих обновлениях используйте оба файла Compose. После замены cookies пересоздайте сервис той же командой. Для отключения выполните

    docker compose -f docker-compose.yaml up -d --no-deps --force-recreate --wait video-services

После отключения удалите файл на VPS и завершите сеанс в аккаунте.
