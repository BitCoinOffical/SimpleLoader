# SimpleLoader

Web service and HTTP API for inspecting video links and streaming video or MP3 audio.

See [ПРОВЕРКА.md](ПРОВЕРКА.md) for deployment notes, known upstream failures and current test results. Run `sh deploy/verify-sources.sh` during maintenance to decode complete real streams from the API container.

## Source addresses

The form and Go API share the exact hostname list in `backend/internal/platforms/hosts.json`. Run `python3 -B deploy/build-pages.py` from the project root after edits, then rebuild the frontend and backend. Keep the proxy's outbound list separate.

Regional Pinterest pins, YouTube privacy embeds, Twitch player recordings, mobile TikTok videos and VK Live recordings are converted to extractor URLs. Both numeric RUTUBE embed paths are supported. Instagram share and vk.cc links must resolve to a post or recording on their own platform. If a link opens a login or another redirect, use the direct video URL.

## RUTUBE

The public page is `/rutube/`. The frontend and API accept direct HTTPS links to individual public videos, Shorts and embedded players on rutube.ru, www.rutube.ru and m.rutube.ru. The API extracts the video ID and drops share parameters. Channels, playlists, private links and live URLs are unsupported. The proxy also permits rtbcdn.ru for media delivery. VK still uses okcdn.ru as a media CDN.

Shares on `https://r2be.ru/<code>` also work in the form, API, previews and ZIP batches. Each code retains its case. Share parameters are dropped before the request. The API asks the shortener for its first redirect through the restricted proxy, validates it as a public RUTUBE recording, and caches up to 128 successful mappings for three minutes. A RUTUBE metadata or playback 404 stops automatic retries and is reported as an unavailable recording.

The handler reuses validated HLS format metadata for up to three minutes in the shared 64-entry RAM cache (at most 64 KiB per RUTUBE entry). It feeds the metadata to yt-dlp on stdin. The next attempt requests fresh data after a failed start. Video is remuxed to MP4, with one-thread encoding only for short cuts starting after zero. MP3 uses an audio track or the lowest available combined rendition. No additional service or persistent media directory is required.

## Site content

Set OPERATOR in deploy/legal.py to the actual operator details before publication. CONTACT supplies the email address for both documents and every downloader footer. Review the retention policy and service providers whenever deployment settings change. Run `python3 -B deploy/build-pages.py` to regenerate the downloader pages, agreement, privacy policy and sitemap. The interactive tutorial uses deploy/guide.html and frontend/guide.js.

## Security design

- Source URLs must use HTTPS on port 443 and an exact approved platform hostname.
- The API container has no external network route. It can reach only the dedicated egress-proxy service on a Docker internal network. The proxy explicitly selects the external bridge as its default gateway using Compose `gw_priority`.
- The egress proxy is a separate, non-root container. It listens only on the private application-network interface, not on its Internet-facing interface. It accepts only HTTPS CONNECT requests to approved provider/CDN hostnames and port 443.
- Before each outbound connection, the proxy obtains public IPv4 addresses with a 30-second bounded cache, rejects the whole DNS response if any address is non-public, and connects to a validated IP address directly. This prevents a second DNS lookup from changing the target between validation and connection.
- The proxy has bounded DNS and connect timeouts, a maximum of 96 active tunnels, a two-minute idle timeout that applies to the tunnel as a whole (a silent request direction never interrupts a streaming response), a 30-second timeout for half-closed tunnels, a bounded HTTP header size, and a health endpoint that is not published to the host.
- yt-dlp configuration files and plugin directories are disabled. Remote component downloads, updates, and execution hooks are disabled. The matching EJS package is installed in the image. The proxy is passed explicitly and proxy environment variables are overwritten for child processes.
- yt-dlp 2026.11.23 is pinned and installed with its default extra; pip resolves the compatible yt-dlp-ejs version required by that release (0.8.0). Deno 2.9.9 is installed as the JavaScript runtime. The runtime does not download challenge scripts from GitHub.
- Each source request has a 45-second metadata timeout, a 140-minute full-download timeout, a 45-minute timeout for fragments assembled on the server, or a 140-minute timeout for streamed fragments. Downloads are streamed with an 8 GiB per-item cap. Batch downloads use a 140-minute timeout. Only the last 16 KiB of downloader stderr are kept, and format identifiers are validated before being passed to yt-dlp.
- The API limits each client IP to 10 requests per minute with a burst of 6 and no more than 3 concurrent API requests. The process also has a global limit of 4 concurrent API requests. A burst of 6 supports a normal three-link flow that performs three metadata requests followed by three download requests. IPv6 clients are grouped by /64.
- The API and proxy run as non-root users in read-only containers with dropped Linux capabilities, no-new-privileges, PID limits, and resource limits. IPv6 is disabled in both containers.
- The host firewall script enables bridge netfilter, blocks special-use/private destinations from the egress-proxy bridge, blocks proxy-to-API initiated connections, and blocks bridge-originated traffic to host services. This requires Docker’s iptables firewall backend and the Linux br_netfilter module.

No application can guarantee that every vulnerability is eliminated. The controls above reduce the exposed attack surface, but the host, Docker daemon, kernel, reverse proxy, DNS infrastructure, and dependencies still need to be maintained and reviewed.

The egress proxy and API share a private Docker bridge so the API can reach the proxy. The supplied host firewall enables bridge packet filtering and adds a proxy-to-API deny rule. Validate that rule against the actual host kernel, Docker firewall backend, and bridge-netfilter settings before public deployment; this repository cannot verify a host firewall from inside the source archive.

## Run

The deployment uses Docker Compose 2.33.1 or later for explicit `gw_priority` routing and five containers.

- The `metrics` service collects error categories over a local FIFO and owns the private SQLite volume. Use `docker compose exec -T metrics python /app/collector.py report` to read recent errors and daily totals. The operator must restrict Docker and host access.
- `frontend`: static web interface and same-origin API reverse proxy; no external network route.
- `video-services`: API and yt-dlp; no direct Internet route.
- `egress-proxy`: the only container with external network access; only approved provider/CDN HTTPS destinations are allowed.
- `port-publisher`: the only host-published entry point, bound to `127.0.0.1:8080`; it forwards to the internal frontend Nginx.

The web interface is served by the `frontend` Nginx container on the private Docker network. The separate `port-publisher` container publishes `127.0.0.1:8080` on the host and forwards traffic to `frontend:8080`. The API is not published directly to the host. Put a TLS reverse proxy in front of `127.0.0.1:8080` before public deployment.

### Host firewall setup

The firewall rules are a required second boundary for the egress-proxy container. The script requires Docker's iptables firewall backend and an active `DOCKER-USER` chain.

1. Start Docker.
2. Install the firewall script and systemd unit:

```sh
sudo install -m 0755 ./deploy/egress-firewall.sh /usr/local/sbin/simpleloader-egress-firewall
sudo install -m 0644 ./deploy/systemd/simpleloader-egress-firewall.service /etc/systemd/system/simpleloader-egress-firewall.service
sudo systemctl daemon-reload
sudo systemctl enable --now simpleloader-egress-firewall.service
```

3. Start the containers:

```sh
docker compose up --build -d
```

The firewall script enables `net.bridge.bridge-nf-call-iptables`, then inserts idempotent rules into Docker's `DOCKER-USER` and host `INPUT` chains. It restricts traffic originating from the proxy egress IP, blocks proxy-initiated connections to the API service, and blocks the two service bridge networks from opening connections to host services. If Docker uses its native nftables backend, install and verify equivalent nftables rules before starting the service; the supplied script intentionally stops rather than pretending to protect a different firewall backend.

### Reverse proxy and client IP

The API trusts only the frontend Nginx container at `172.31.0.4/32`. Nginx overwrites `X-Real-IP` and `X-Forwarded-For` using the connection address it observes. Direct access to the API is not published. Do not broaden `TRUSTED_PROXIES` to an untrusted subnet.

When placing a separate TLS reverse proxy in front of the frontend, configure that proxy to overwrite the forwarded-client-IP header and configure Nginx real-IP handling to trust only the exact source address or CIDR of that reverse proxy. Otherwise, requests may be counted against the reverse proxy's address rather than each visitor's address. Never trust arbitrary client-supplied forwarding headers.

The limit is per IP, not per authenticated account. Users behind the same NAT share the three-concurrent-request limit. IPv6 addresses within the same /64 share a bucket to make simple address rotation less effective. The in-memory limiter is per process: restarting the API resets its counters, and multiple API replicas need shared enforcement.

## Frontend

The frontend is a static HTML, CSS, and JavaScript application served by Nginx. It calls the existing API on the same origin:

- `POST /api/v1/video/info?url=...` to retrieve metadata.
- `GET /api/v1/video/download?url=...&format_id=...&mode=video` to stream video.
- `GET /api/v1/video/download?url=...&mode=audio` to transcode the best audio-only stream to MP3 and stream it to the client.

The interface accepts up to three URLs, analyzes them concurrently, and shows thumbnail/metadata cards below the input. Users can download video or MP3 audio, select video quality, choose a time fragment in a dialog, preview the first 30 seconds of the selected range, and download individual items or one ZIP archive. Fragment length is not limited (positions up to 48 hours); a selected fragment can be removed again with the "Убрать фрагмент" button, after which the whole recording is downloaded. Fragments require a finite-duration recording; active live streams are rejected. The frontend sends delivery=stream for every download, including ZIP files. Video is normally remuxed to fragmented MP4 and cuts may start at an earlier keyframe. For more precise cuts, streamed VK, Instagram, RUTUBE and TikTok video segments of up to 60 seconds with a nonzero start use one x264 encoding thread. The same applies to their previews. VK Clips links can be pasted directly or shared from a feed with the selected clip in the z parameter. A public post may still be unavailable from the server network. Audio is encoded as MP3. The old file-based API for short fragments remains available without the stream parameter (10 minutes for video, 60 for audio, maximum output 120 MiB). Preview generation is limited to 30 seconds and 24 MiB, with a 48 MiB scratch cap, and is buffered in memory before it is sent to the browser. Loading, unsupported-link, server-error, and rate-limit messages are shown in Russian. The layout is responsive. No frontend framework or package installation is required.

The archive contains a production .env with non-secret Compose defaults. For a fresh checkout use `cp .env.example .env` only if no local configuration exists. Keep existing deployment-specific settings. Compose passes `.env` into the API container; `config.NewLoad` parses each config section and validates it at startup. Keep production credentials out of `.env.example`.

Runtime variables:

| Variable | Default | Purpose |
|---|---:|---|
| `APP_ENV` | `prod` | `prod` or `dev` logger mode |
| `DEBUG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error` |
| `PORT` | `8080` | Go API listen port; keep in sync with Nginx and health check |
| `EGRESS_PROXY_URL` | required | Internal egress proxy address |
| `EGRESS_DNS_FALLBACK` | `1.1.1.1` | Egress proxy only. Public IPv4 resolver used after a system DNS error. Set `off` to disable. |
| `TRUSTED_PROXIES` | empty | Comma-separated trusted proxy CIDRs |
| `RATE_LIMIT_REQUESTS_PER_MINUTE` | `10` | Token refill rate per client IP |
| `RATE_LIMIT_BURST` | `6` | Token burst per client IP; supports three metadata lookups followed by one ZIP download request |
| `RATE_LIMIT_MAX_CONCURRENT_PER_IP` | `3` | Maximum active requests per client IP |
| `RATE_LIMIT_MAX_CONCURRENT_GLOBAL` | `4` | Maximum active API requests across the process |
| `RATE_LIMIT_MAX_TRACKED_CLIENTS` | `20000` | Bound on in-memory client state |
| `RATE_LIMIT_CLIENT_TTL` | `15m` | Idle client-state expiry |
| `SERVER_SHUTDOWN_TIMEOUT` | `10s` | Graceful shutdown deadline |

Start the full stack with `docker compose up --build -d`, then open `http://127.0.0.1:8080`. The frontend container has no external network route and can reach the API only on the private Docker network. Compose waits for the API health check before starting the frontend, then waits for frontend health before starting `port-publisher`.

The API writes JSON logs to stdout/stderr. Follow them with `docker compose logs -f video-services`. A successful bind is logged as `HTTP server listening`; HTTP requests are logged with route, method, status, latency, and response size. Query strings are intentionally excluded from request logs. The `/healthz` endpoint is used by Docker health checks and is excluded from request logs.

## API

### Download multiple links

`GET /api/v1/video/download-all?items=<base64url-json>` streams one ZIP archive containing up to three requested items, so the browser receives all files in one download instead of blocking multiple download prompts. Each item may use `mode: "video"` or `mode: "audio"`; audio uses yt-dlp `bestaudio/best` (audio-only when the source has it, otherwise the combined stream) and is transcoded to MP3 through FFmpeg. The archive is streamed directly to the response and is not first buffered in browser memory. Items are processed sequentially to keep downloader and FFmpeg resource use bounded. The batch context, Go HTTP write timeout and both Nginx proxy timeouts cover a full three-item run. The quality list includes container, resolution, FPS, codecs, bitrate, estimated size and, where otherwise identical, the yt-dlp format ID.


```text
POST /api/v1/video/info?url=https://www.youtube.com/watch?v=VIDEO_ID
GET  /api/v1/video/preview?url=https://www.youtube.com/watch?v=VIDEO_ID&start=135&end=520&mode=video
GET  /api/v1/video/download?url=https://www.youtube.com/watch?v=VIDEO_ID&format_id=FORMAT_ID&mode=video&start=135&end=520
GET  /api/v1/video/download?url=https://www.youtube.com/watch?v=VIDEO_ID&mode=audio&start=135&end=520
```

`start` and `end` are seconds from the beginning of a completed recording. Both must be supplied; the selected section must be at least one second long; there is no upper limit. The optional `delivery=stream` parameter forces a streamed response, and a `413` reply with `"code": "fragment_needs_stream"` tells the client to repeat the request with it. The server verifies that the source is not live and that the requested end does not exceed its duration. The preview endpoint returns only the first 30 seconds from the selected start (MP4 for video, MP3 for audio), not the entire selected segment. It is intended as a quick confirmation sample before download.

The info endpoint accepts the URL in the query string, matching the current API. The downloader streams results and does not store completed media on persistent storage. MP3 conversion uses an FFmpeg pipe between yt-dlp and the HTTP response; it does not create an intermediate media file. Audio conversion requires FFmpeg, which is installed in the API image.

### Pinterest extraction

Pinterest uses a dedicated Go extractor instead of yt-dlp's `PinResource` metadata endpoint. Short `pin.it` links are resolved with a `HEAD` redirect response and the destination is validated before use. The extractor then requests the canonical public pin page through the egress proxy and inspects embedded Relay/SSR JSON, JSON-LD, and Open Graph metadata for progressive MP4 or HLS media URLs. Progressive MP4 is preferred when available; HLS is retained as a fallback. Only HTTPS media URLs on Pinterest's `pinimg.com` CDN are accepted, and the existing egress proxy still validates public destination IPs before connecting. The same media-resolution path is used by metadata, direct download, MP3 conversion, fragment preview, and batch ZIP endpoints. This supports publicly accessible server-rendered pins only; private pins, pages blocked by Pinterest, and pages that omit media metadata return an error rather than attempting to bypass access controls.

## Streaming model and diagnostics

Site downloads use a pooled 256 KiB copy buffer and a 32 KiB startup buffer per active transfer. Each process runs in an isolated tmpfs directory which is deleted when the response ends. Native HLS downloads use one segment worker and fail on unavailable fragments. Twitch HLS uses the AAC bitstream filter when repackaging MPEG-TS. Pinterest streams via FFmpeg through the restricted proxy, with the CDN URL re-resolved for a retry.

API requests without try can restart once before the first client write. The browser makes up to three attempts for a transient failure, including the initial request. It sends try=0, 1 or 2. ZIP requests share that budget. Individual segments can be retried twice. Partial ZIP failures are listed in download-errors.txt. Startup timeout is 45 seconds per attempt, or 95 seconds for direct Twitch VOD audio. After commitment a 90-second inactivity timer cancels the pipeline. A failed transfer aborts the HTTP response. Range resume is not supported. The site requests a short-lived first-party receipt cookie using a random 24-hex-digit ID. It reports response start, not final disk persistence. Errors before streaming use HTTP 204 plus a status cookie to avoid downloading JSON. Clients without a receipt retain normal error codes and JSON. Up to 12 site downloads may wait eight seconds for a free execution slot. Rate limits remain in force.

### Twitch VOD audio

For public /videos/ recordings, the MP3 streaming path asks yt-dlp for the audio playlist, selects overlapping HLS segments, and supplies the initialization map and media bytes to one FFmpeg process in order. A maximum of four requests per job are in flight, with up to 2 MiB of payload per part. Transient errors and incomplete parts are retried up to twice before any bytes of that part enter the encoder. All requests use the configured proxy. Unsupported playlist layouts use the existing yt-dlp path when no bytes have been committed. No full recording or MP3 is stored on the server.

Run `sh deploy/verify-twitch-audio.sh` from the Compose directory to stream and decode the reported 47:46 interval through the running API. For another public VOD, supply the URL, start and end in seconds as three arguments. The script checks EOF and decoded duration with a half-second tolerance. Run when the server has spare capacity, since decoding uses additional CPU.

A failed download is logged with `cause` (`client_disconnected`, `server_time_limit` or `downloader_failed`), elapsed time, bytes sent, the downloader exit status and a sanitized tail of its stderr. `client_disconnected` means the browser or a reverse proxy in front of the API closed the request. The egress proxy logs one debug line per tunnel (`egress tunnel closed`) with byte counters and the reason each side ended (`eof`, `idle_timeout`, `read_error: ...`).

If a TLS reverse proxy is placed in front of `127.0.0.1:8080`, disable response buffering for `/api/` and raise its read/send timeouts to match the 145-minute limits used here; a default 60-second read timeout cancels downloads whose first byte takes longer to prepare.

Run `sh deploy/verify-downloads.sh "URL"` from the Compose directory. The script calls the API inside the container, drains each fragment and probes a prefix of each result. Full-file checks stop at 2 MiB by default, so client cancellation logs are expected. Set `VERIFY_FULL=1` to read complete downloads. The test does not cover the public TLS proxy or browser.

## Tests

Run from `backend`:

```sh
gofmt -w $(find ./cmd ./config ./internal -name '*.go' -type f)
go test ./...
go test -race ./...
go vet ./...
```

The test suite includes these cases:

- Configuration: defaults, environment parsing, invalid app mode/port/log level, required egress proxy, malformed trusted-proxy CIDRs, duration parsing, and limiter bounds.
- Observability and server startup: request log fields, HTTP status log levels, omission of query strings, health-check log suppression, and the `/healthz` response.
- URL validation: supported platform URLs, case normalization, trailing DNS dot, HTTPS-only policy, standard port, rejected hosts, lookalike domains, embedded credentials, literal IPs, malformed ports, newline/backslash input, surrounding whitespace, and length limit.
- IP validation: public IPv4/IPv6, RFC1918, loopback, unspecified, link-local, carrier-grade NAT, documentation, benchmarking, multicast, reserved ranges, NAT64, 6to4, IPv4-mapped IPv6, and invalid DNS answers.
- DNS and proxy: resolver failure, empty answers, mixed public/private answers, result-count cap, malformed CONNECT authority, non-443 ports, non-allowlisted host, non-CONNECT methods, DNS pinning, successful tunnel, tunnel shutdown, and health endpoint.
- Rate/concurrency: token burst, refill, per-IP independence, 10 requests/minute behavior, 3 concurrent requests per IP, rejection of the fourth, global capacity, release, state expiry/capacity, IPv6 /64 grouping, and forwarded-header trust boundary.
- HTTP/downloader: request URI and body limits, security headers, invalid and duplicate query parameters, malformed query escapes, format-ID allowlist, video/audio mode validation, audio-only source selection, FFmpeg MP3 pipe arguments, restricted proxy arguments, ignored config/plugin/remote components, bounded metadata output, bounded stderr, and maximum streamed bytes. Pinterest: short-link redirect validation, Relay/SSR JSON parsing, Story Pin video parsing, JSON-LD/Open Graph fallback, progressive MP4 selection, and rejection of untrusted CDN URLs.

## Operational limits

The IP limiter is in memory and applies to one API process. Multiple replicas need a shared limiter such as Redis or equivalent enforcement at the trusted edge. The current Compose deployment starts one API instance.

Keep Go, the base images, yt-dlp, yt-dlp-ejs, Deno, FFmpeg and platform extractor dependencies updated. Run dependency and image vulnerability scans after updates. The provider/CDN allowlist may need changes as platforms change; add only verified hostnames and retain DNS/IP checks.

## Password validation helper

The backend registers a custom `password` validation tag for future request DTOs. Use `binding:"required,password"` on password fields. The policy accepts 12–128 Unicode code points and rejects carriage-return and line-feed characters; spaces and other characters are allowed. This project currently has no registration, login, or password-bearing API endpoint, so the validator is registered but is not attached to an HTTP route.

## Local frontend publishing

The `frontend` service remains on the internal-only Docker network and does not publish a host port. The `port-publisher` service is the only component that publishes `127.0.0.1:8080`; it is attached to the internal network to reach Nginx and to a separate bridge network for Docker port publishing. Its Nginx configuration forwards requests only to the fixed `frontend:8080` upstream.

After starting the project, verify the published port with:

```bash
docker compose port port-publisher 8080
curl -I http://127.0.0.1:8080
```

`docker compose port frontend 8080` is intentionally not applicable because `frontend` no longer publishes a host port.

The host firewall script blocks new outbound forwarded connections from the port-publisher's external-network address, allows that proxy to connect only to the fixed frontend address on TCP/8080, and allows established replies. Re-run the firewall setup after deploying this change if the host firewall rules are managed manually.
