#!/bin/sh
# Usage: sh deploy/verify-downloads.sh URL [format_id]
# Test the deployed API, including its Pinterest resolver and egress proxy.
set -eu
: "${1:?Pass a public video URL}"
docker compose exec -T video-services python - "$1" "${2:-}" "${VERIFY_FULL:-0}" <<'PY'
import http.client
import json
import subprocess
import sys
import urllib.parse

source, quality, full = sys.argv[1:]
def request(action, **params):
    conn = http.client.HTTPConnection('127.0.0.1', 8080, timeout=150)
    query = urllib.parse.urlencode(dict(url=source, **params))
    conn.request('POST' if action == 'info' else 'GET', '/api/v1/video/' + action + '?' + query)
    response = conn.getresponse()
    if response.status != 200:
        conn.close()
        raise RuntimeError(f'HTTP {response.status}')
    return conn, response

conn, response = request('info')
info = json.load(response)
conn.close()
duration = float(info.get('duration') or 0)
print('Metadata OK, duration (s):', duration, flush=True)
failed = False
for fragment in (True, False):
    for mode in ('video', 'audio'):
        label = ('fragment ' if fragment else 'full ') + mode
        params = dict(mode=mode, delivery='stream')
        if mode == 'video' and quality:
            params['format_id'] = quality
        if fragment:
            if duration < 1:
                print(label, 'unavailable: no duration')
                failed = True
                continue
            params.update(start=0, end=min(15, int(duration)))
        conn = None
        try:
            conn, response = request('download', **params)
            # Probe a bounded prefix. Drain the rest for fragments and
            # optionally for full media, without storing the file.
            prefix = response.read(2 << 20)
            size = len(prefix)
            if fragment or full == '1':
                while chunk := response.read(256 << 10):
                    size += len(chunk)
            complete = response.isclosed()
            conn.close()
            result = subprocess.run(['ffprobe','-v','quiet','-show_entries',
                'stream=codec_name,codec_type','-of','json','pipe:0'],
                input=prefix, capture_output=True, timeout=15, check=True)
            streams = json.loads(result.stdout)['streams']
            if not any(s.get('codec_type') == mode and
                       (mode != 'audio' or s.get('codec_name') == 'mp3') for s in streams):
                raise ValueError('missing media track')
            print(label, 'EOF' if complete else 'START ONLY', size, streams, flush=True)
        except Exception as exc:
            print(label, 'FAILED', type(exc).__name__, str(exc)[:160], flush=True)
            failed = True
        finally:
            if conn is not None:
                conn.close()
sys.exit(int(failed))
PY
