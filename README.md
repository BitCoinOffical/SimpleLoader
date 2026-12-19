# SimpleLoader

Web service and HTTP API for inspecting video links and streaming video or MP3 audio.

## Security design

- Source URLs must use HTTPS on port 443 and an exact approved platform hostname.
- The API container has no external network route. It can reach only the dedicated egress-proxy service on a Docker internal network. The proxy explicitly selects the external bridge as its default gateway using Compose `gw_priority`.
- The egress proxy is a separate, non-root container. It listens only on the private application-network interface, not on its Internet-facing interface. It accepts only HTTPS CONNECT requests to approved provider/CDN hostnames and port 443.
- Before each outbound connection, the proxy resolves the destination, rejects the whole DNS response if any address is non-public, and connects to a validated IP address directly. This prevents a second DNS lookup from changing the target between validation and connection.
- The proxy has bounded DNS and connect timeouts, a maximum of 96 active tunnels, a two-minute idle timeout that applies to the tunnel as a whole (a silent request direction never interrupts a streaming response), a 30-second timeout for half-closed tunnels, a bounded HTTP header size, and a health endpoint that is not published to the host.
- yt-dlp configuration files and plugin directories are disabled. Remote component downloads, updates, and execution hooks are disabled. The matching EJS package is installed in the image. The proxy is passed explicitly and proxy environment variables are overwritten for child processes.
- yt-dlp 2026.11.23 is pinned and installed with its default extra; pip resolves the compatible yt-dlp-ejs version required by that release (0.8.0). Deno 2.9.9 is installed as the JavaScript runtime. The runtime does not download challenge scripts from GitHub.
- Each source request has a 45-second metadata timeout, a 20-minute full-download timeout, a 45-minute timeout for fragments assembled on the server, or a 140-minute timeout for streamed fragments. Downloads are streamed with a 1 GiB cap. Batch downloads use a 140-minute timeout. Only the last 16 KiB of downloader stderr are kept, and format identifiers are validated before being passed to yt-dlp.
- The API limits each client IP to 10 requests per minute with a burst of 6 and no more than 3 concurrent API requests. The process also has a global limit of 12 concurrent API requests. A burst of 6 supports a normal three-link flow that performs three metadata requests followed by three download requests. IPv6 clients are grouped by /64.
- The API and proxy run as non-root users in read-only containers with dropped Linux capabilities, no-new-privileges, PID limits, and resource limits. IPv6 is disabled in both containers.
- The host firewall script enables bridge netfilter, blocks special-use/private destinations from the egress-proxy bridge, blocks proxy-to-API initiated connections, and blocks bridge-originated traffic to host services. This requires Docker’s iptables firewall backend and the Linux br_netfilter module.

No application can guarantee that every vulnerability is eliminated. The controls above reduce the exposed attack surface, but the host, Docker daemon, kernel, reverse proxy, DNS infrastructure, and dependencies still need to be maintained and reviewed.

The egress proxy and API share a private Docker bridge so the API can reach the proxy. The supplied host firewall enables bridge packet filtering and adds a proxy-to-API deny rule. Validate that rule against the actual host kernel, Docker firewall backend, and bridge-netfilter settings before public deployment; this repository cannot verify a host firewall from inside the source archive.

## Run

The deployment uses Docker Compose 2.33.1 or later for explicit `gw_priority` routing and four containers:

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

The interface accepts up to three URLs, analyzes them concurrently, and shows thumbnail/metadata cards below the input. Users can download video or MP3 audio, select video quality, choose a time fragment in a dialog, preview the first 30 seconds of the selected range, and download individual items or one ZIP archive. Fragment length is not limited (positions up to 48 hours); a selected fragment can be removed again with the "Убрать фрагмент" button, after which the whole recording is downloaded. Fragments require a finite-duration recording; active live streams are rejected. Short fragments (video up to 10 minutes, audio up to 60 minutes) are assembled one at a time in a RAM-backed Docker tmpfs scratch directory (up to 240 MiB, output up to 120 MiB), which yields a regular seekable file with a known size; the directory is removed immediately after the response. Longer fragments, and short ones that do not fit, are streamed without touching the scratch space: `yt-dlp --download-sections -o -` -> FFmpeg (MP3 encoding, or stream-copy repackaging into fragmented MP4) -> HTTP response. A streamed response has no Content-Length; if it breaks off after the first byte the server drops the connection so the browser reports a failed download instead of keeping a truncated file. Preview generation is limited to 30 seconds and 24 MiB, with a 48 MiB scratch cap, and is buffered in memory before it is sent to the browser. Loading, unsupported-link, server-error, and rate-limit messages are shown in Russian. The layout is responsive. No frontend framework or package installation is required.

The repository includes `.env.example`. Create your local configuration with `cp .env.example .env`; the `.env` file is deliberately excluded from shared archives so local credentials are not overwritten or disclosed. Compose passes `.env` into the API container; `config.NewLoad` parses each config section and validates it at startup. Keep production credentials out of `.env.example`.

Runtime variables:

| Variable | Default | Purpose |
|---|---:|---|
| `APP_ENV` | `prod` | `prod` or `dev` logger mode |
| `DEBUG_LEVEL` | `info` | `debug`, `info`, `warn`, or `error` |
| `PORT` | `8080` | Go API listen port; keep in sync with Nginx and health check |
| `EGRESS_PROXY_URL` | required | Internal egress proxy address |
| `TRUSTED_PROXIES` | empty | Comma-separated trusted proxy CIDRs |
| `RATE_LIMIT_REQUESTS_PER_MINUTE` | `10` | Token refill rate per client IP |
| `RATE_LIMIT_BURST` | `6` | Token burst per client IP; supports three metadata lookups followed by one ZIP download request |
| `RATE_LIMIT_MAX_CONCURRENT_PER_IP` | `3` | Maximum active requests per client IP |
| `RATE_LIMIT_MAX_CONCURRENT_GLOBAL` | `12` | Maximum active API requests across the process |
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

Full downloads are piped `yt-dlp -> (FFmpeg for MP3) -> HTTP response` with a fixed 256 KiB relay buffer; nothing is written to persistent storage. For segmented sources (HLS/DASH) yt-dlp keeps the fragment it is currently downloading in a temporary file in its working directory, so every stream runs in its own directory under the RAM-backed `/tmp` and that directory is deleted when the response ends. Streams download one fragment at a time: this gives back-pressure, so a slow client can never make fragments accumulate in memory. A selected video-only quality is merged with the best audio track; when yt-dlp has to merge two formats while writing to stdout it produces MPEG-TS.

A failed download is logged with `cause` (`client_disconnected`, `server_time_limit` or `downloader_failed`), elapsed time, bytes sent, the downloader exit status and a sanitized tail of its stderr. `client_disconnected` means the browser or a reverse proxy in front of the API closed the request. The egress proxy logs one debug line per tunnel (`egress tunnel closed`) with byte counters and the reason each side ended (`eof`, `idle_timeout`, `read_error: ...`).

If a TLS reverse proxy is placed in front of `127.0.0.1:8080`, disable response buffering for `/api/` and raise its read/send timeouts to match the 145-minute limits used here; a default 60-second read timeout cancels downloads whose first byte takes longer to prepare.

`deploy/verify-downloads.sh` runs real downloads through the egress proxy from inside the API container and checks every result with ffprobe. Run it on the server after each deployment; it is the only check that proves a provider actually works.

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
