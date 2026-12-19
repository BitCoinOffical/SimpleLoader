#!/bin/sh
# Real-network verification for SimpleLoader. Run on the server, from the
# directory that contains docker-compose.yaml:
#
#   sh deploy/verify-downloads.sh "https://www.twitch.tv/videos/<id>" [format]
#
# Every step runs inside the API container through the restricted egress
# proxy, with the same yt-dlp options the API uses, never waits for input and
# has a hard time limit. Results are verified with ffprobe, then deleted.
set -u

URL="${1:-}"
FORMAT="${2:-}"
PROXY="${EGRESS_PROXY_URL:-http://egress-proxy:3128}"
if [ -z "$URL" ]; then
    printf '%s\n' "usage: sh deploy/verify-downloads.sh <video-url> [format-id]" >&2
    exit 2
fi

FAILED=0
run() {
    name="$1"
    shift
    printf '\n=== %s ===\n' "$name"
    if docker compose exec -T video-services sh -c "$*"; then
        printf 'RESULT %s: OK\n' "$name"
    else
        printf 'RESULT %s: FAILED (exit %s)\n' "$name" "$?"
        FAILED=1
    fi
}

COMMON="--ignore-config --no-plugin-dirs --no-update --no-playlist --no-part --no-colors --proxy $PROXY --socket-timeout 15 --downloader m3u8:native"
FORMAT_ARG=""
if [ -n "$FORMAT" ]; then
    FORMAT_ARG="-f '${FORMAT}[acodec!=none]/${FORMAT}+bestaudio/${FORMAT}'"
fi
WORK='d=$(mktemp -d /tmp/verify-XXXXXX) && cd "$d" && trap "rm -rf $d" EXIT'
PROBE='ffprobe -v error -show_entries format=format_name,duration,size:stream=codec_type,codec_name -of default=nw=1'

run "1. metadata" \
    "timeout 60 yt-dlp $COMMON --quiet --print '%(id)s | %(duration)s s | %(format_id)s' '$URL'"

# Same pipeline as GET /api/v1/video/download: stdout stream, one fragment at
# a time. Limited to the first 200 MiB so the RAM-backed /tmp is not filled.
run "2. full stream to stdout (first 200 MiB at most)" \
    "$WORK && (timeout 600 yt-dlp $COMMON --quiet --concurrent-fragments 1 $FORMAT_ARG -o - '$URL' | head -c 209715200 > out.bin; true) && ls -l out.bin && test -s out.bin && $PROBE out.bin"

run "3. audio stream to MP3" \
    "$WORK && (timeout 600 yt-dlp $COMMON --quiet --concurrent-fragments 1 -f 'bestaudio/best' -o - '$URL' | head -c 104857600 | ffmpeg -hide_banner -loglevel error -i pipe:0 -map 0:a:0 -vn -codec:a libmp3lame -q:a 2 -f mp3 out.mp3; true) && ls -l out.mp3 && test -s out.mp3 && $PROBE out.mp3"

# Same as a fragment request: yt-dlp drives FFmpeg through the proxy. FFmpeg
# may print keep-alive/TLS warnings; only the exit code and ffprobe decide.
run "4. 30-second fragment (FFmpeg through the proxy)" \
    "$WORK && timeout 300 yt-dlp $COMMON --concurrent-fragments 4 $FORMAT_ARG --download-sections '*00:00:10-00:00:40' -o 'fragment.%(ext)s' '$URL' && ls -l && $PROBE fragment.*"

# The API adds these to every fragment download: FFmpeg's own messages become
# visible (yt-dlp --quiet silences FFmpeg otherwise) and a stalled connection
# is given up after 20 seconds.
FFARGS="--downloader-args 'ffmpeg_i:-rw_timeout 20000000' --downloader-args 'ffmpeg:-loglevel warning'"
STREAM_AUDIO='bestaudio[ext=webm]/bestaudio[protocol^=m3u8]/bestaudio[ext=mp4]/best[protocol^=m3u8]/best[ext=mp4]/best[ext=webm]/bestaudio/best'

# Long fragments are streamed: yt-dlp -> FFmpeg (MP4 repackaging) -> client.
run "5. streamed video fragment, 2 minutes, repackaged to MP4" \
    "$WORK && (timeout 600 yt-dlp $COMMON --quiet $FFARGS --concurrent-fragments 1 $FORMAT_ARG --download-sections '*00:00:10-00:02:10' -o - '$URL' | ffmpeg -hide_banner -loglevel error -nostdin -i pipe:0 -map '0:v:0?' -map '0:a:0?' -codec copy -strict experimental -avoid_negative_ts make_zero -movflags +frag_keyframe+empty_moov+default_base_moof -f mp4 pipe:1 > out.mp4) ; ls -l out.mp4 && test -s out.mp4 && $PROBE out.mp4"

run "6. streamed audio fragment, 5 minutes, to MP3" \
    "$WORK && (timeout 600 yt-dlp $COMMON --quiet $FFARGS --concurrent-fragments 1 -f '$STREAM_AUDIO' --download-sections '*00:00:10-00:05:10' -o - '$URL' | ffmpeg -hide_banner -loglevel error -nostdin -i pipe:0 -map 0:a:0 -vn -codec:a libmp3lame -q:a 2 -f mp3 pipe:1 > out.mp3) ; ls -l out.mp3 && test -s out.mp3 && $PROBE out.mp3"

# The request that failed with "ffmpeg exited with code 1": a 30-minute audio
# fragment assembled in /tmp. FFmpeg now prints why it stops. Needs a
# recording of at least 30 minutes.
run "7. assembled 30-minute audio fragment" \
    "$WORK && timeout 900 yt-dlp $COMMON --quiet $FFARGS --concurrent-fragments 4 -f 'bestaudio/best' --download-sections '*00:00:00-00:30:00' -o 'fragment.%(ext)s' '$URL' && ls -l && $PROBE fragment.*"

# Start the stack with EGRESS_LOG_LEVEL=debug to see every tunnel here;
# failed tunnels (resets, broken writes) are logged at the default level.
printf '\n=== egress proxy: last tunnel records ===\n'
docker compose logs --since 15m egress-proxy 2>/dev/null | grep -E 'egress (tunnel (closed|failed)|CONNECT (rejected|failed))' | tail -n 40

if [ "$FAILED" -eq 0 ]; then
    printf '\nALL CHECKS PASSED\n'
else
    printf '\nSOME CHECKS FAILED - send the full output of this script\n'
fi
exit "$FAILED"
