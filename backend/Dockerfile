FROM golang:1.27 AS builder

WORKDIR /videos

COPY go.mod go.sum ./

RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -o video-main ./cmd

FROM debian:bookworm-slim

RUN apt-get update && \
    apt-get install -y python3 python3-pip ffmpeg curl unzip && \
    pip3 install --break-system-packages -U yt-dlp && \
    curl -fsSL https://deno.land/install.sh | sh && \
    rm -rf /var/lib/apt/lists/*

ENV PATH="/root/.deno/bin:${PATH}"
ENV YTDLP_REMOTE_COMPONENTS="ejs:github"

WORKDIR /videos

COPY --from=builder /videos/video-main .

RUN chmod +x video-main