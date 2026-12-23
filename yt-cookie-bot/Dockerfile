FROM golang:1.24-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download || true
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -o /out/yt-cookie-bot .

FROM alpine:3.21
RUN apk add --no-cache chromium nss freetype harfbuzz ca-certificates tzdata
RUN addgroup -S -g 10001 cookiebot && adduser -S -u 10001 -G cookiebot cookiebot
WORKDIR /app
COPY --from=builder /out/yt-cookie-bot /app/yt-cookie-bot
ENV CHROME_BIN=/usr/bin/chromium-browser
USER 10001:10001
ENTRYPOINT ["/app/yt-cookie-bot"]
