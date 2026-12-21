#!/bin/sh
# Use during maintenance. Decodes complete media and two previews for each URL.
set -eu
cd "$(dirname "$0")/.."
docker compose exec -T video-services python - "$@" < deploy/verify-sources.py
