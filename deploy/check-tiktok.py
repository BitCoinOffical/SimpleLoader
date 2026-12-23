"""Run via docker compose exec -T video-services python - < deploy/check-tiktok.py."""
import http.client
import json
import os
import subprocess
from urllib.parse import urlencode

if os.getenv('SL_TIKWM') != '1':
    raise SystemExit('SL_TIKWM выключен')
source = 'https://vt.tiktok.com/ZSGTjtBeg/'
def call(action, **args):
    conn = http.client.HTTPConnection('127.0.0.1', int(os.getenv('PORT','8080')), timeout=145)
    path = '/api/v1/video/' + action + '?' + urlencode(dict(url=source, **args))
    conn.request('POST' if action == 'info' else 'GET', path)
    response = conn.getresponse()
    if response.status != 200:
        raise SystemExit(f'{action}: HTTP {response.status}')
    return response

with call('info') as response:
    meta = json.loads(response.read(1048576))
if meta.get('tiktok_audio') or not meta.get('formats'):
    raise SystemExit('Видео недоступно. Проверьте TikWM и egress-proxy.')
print('Форматов:', len(meta['formats']), flush=True)
with call('download', mode='video', delivery='stream', ext='mp4') as response:
    cmd = ['ffmpeg','-v','error','-xerror','-i','pipe:0','-map','0:v:0','-map','0:a:0',
           '-stats_period','30','-progress','pipe:1','-f','null','-']
    with subprocess.Popen(cmd, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        size = 0
        with proc.stdin:
            while chunk := response.read(65536):
                size += len(chunk)
                if size > 100 << 20:
                    raise SystemExit('Превышен размер контрольного ролика')
                proc.stdin.write(chunk)
        progress = dict(line.split('=',1) for line in proc.stdout.read().decode().splitlines() if '=' in line)
        if proc.wait() or progress.get('progress') != 'end' or int(progress.get('frame',0)) < 1000 or int(progress.get('out_time_us',0)) < 172000000:
            raise SystemExit('Поток неполный или FFmpeg не смог декодировать видео со звуком')
print('PASS TikTok', size, 'байт', progress['out_time'], 'видео + звук')
