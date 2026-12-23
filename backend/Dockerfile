FROM golang:1.27.5-bookworm AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/video-main ./cmd && \
    CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/egress-proxy ./cmd/egressproxy

FROM denoland/deno:bin-2.9.9 AS deno

FROM python:3.11-slim-bookworm AS api

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates ffmpeg && \
    rm -rf /var/lib/apt/lists/* && \
    python -m pip install --break-system-packages --no-cache-dir "yt-dlp[default,curl-cffi]==2026.11.23" && \
    python -m pip check && \
    groupadd --system --gid 10001 app && \
    useradd --system --uid 10001 --gid 10001 --home-dir /home/app --create-home app && \
    mkdir -p /app /tmp/yt-dlp-cache && \
    chown -R 10001:10001 /app /home/app /tmp/yt-dlp-cache

COPY tiktok_media.py /app/tiktok_media.py
COPY youtube_session.py /app/youtube_session.py
COPY --from=deno /deno /usr/local/bin/deno
COPY --from=builder /out/video-main /app/video-main

ENV HOME=/home/app
ENV XDG_CACHE_HOME=/tmp/yt-dlp-cache
ENV TMPDIR=/tmp

RUN mkdir -p /events && chown 10001:10001 /events && chmod 700 /events
WORKDIR /app
USER 10001:10001

CMD ["./video-main"]

FROM debian:bookworm-slim AS egress-proxy

RUN apt-get update && \
    apt-get install -y --no-install-recommends ca-certificates && \
    rm -rf /var/lib/apt/lists/* && \
    groupadd --system --gid 10001 app && \
    useradd --system --uid 10001 --gid 10001 --home-dir /home/app --create-home app && \
    mkdir -p /app && \
    chown -R 10001:10001 /app /home/app

COPY --from=builder /out/egress-proxy /app/egress-proxy

RUN mkdir -p /events && chown 10001:10001 /events && chmod 700 /events
WORKDIR /app
USER 10001:10001

CMD ["./egress-proxy"]
