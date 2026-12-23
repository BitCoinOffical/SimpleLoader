"""Private per-process cookie jar for public YouTube videos only."""
import io
import os
import re
import sys
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

import yt_dlp

SECRET = Path('/run/secrets/youtube.txt')


def video_id(raw):
    url = urlsplit(raw)
    host = url.hostname
    if url.scheme != 'https' or url.username is not None or url.port not in (443, None):
        raise PermissionError
    parts = url.path.strip('/').split('/')
    if host == 'youtu.be' and len(parts) == 1:
        key = parts[0]
    elif host in ('www.youtube.com', 'youtube.com', 'm.youtube.com', 'music.youtube.com'):
        if parts == ['watch']:
            key, = parse_qs(url.query).get('v', ())
        elif len(parts) == 2 and parts[0] in ('shorts', 'embed', 'live', 'v'):
            key = parts[1]
        else:
            raise PermissionError
    else:
        raise PermissionError
    if not re.fullmatch(r'[A-Za-z0-9_-]{11}', key):
        raise PermissionError
    return key


def cookie_file(path):
    if path.stat().st_size > 131072 or path.stat().st_mode & 0o077:
        raise PermissionError
    lines = []
    for line in path.read_text(encoding='utf-8-sig').splitlines():
        line = line.removeprefix('#HttpOnly_')
        if not line or line.startswith('#'):
            continue
        fields = line.split('\t')
        if len(fields) != 7 or fields[0] not in ('.youtube.com', 'www.youtube.com', 'youtube.com', 'm.youtube.com', 'music.youtube.com'):
            raise PermissionError
        lines.append(line)
    if not lines:
        raise PermissionError
    return io.StringIO('# Netscape HTTP Cookie File\n' + '\n'.join(lines) + '\n')


class PublicVideo(yt_dlp.YoutubeDL):
    def sanitize_info(self, info_dict, remove_private_keys=False):
        # Only trim --dump-json output. Never change the actual media selection.
        if self.params.get('forcejson') and info_dict.get('extractor_key') == 'Youtube':
            fields = ('id', 'title', 'thumbnail', 'duration', 'is_live', 'fps', 'filesize')
            fmt_fields = ('format_id', 'height', 'width', 'fps', 'ext', 'vcodec',
                          'acodec', 'filesize', 'filesize_approx', 'tbr', 'format_note',
                          'resolution', 'protocol', 'has_drm')
            compact = {k: info_dict[k] for k in fields if k in info_dict}
            compact['formats'] = [
                {k: fmt[k] for k in fmt_fields if k in fmt}
                for fmt in info_dict.get('formats') or () if isinstance(fmt, dict)
            ]
            info_dict = compact
        return super().sanitize_info(info_dict, remove_private_keys)

    def process_ie_result(self, ie_result, download=True, extra_info=None):
        if (ie_result.get('_type', 'video') != 'video' or ie_result.get('id') != self.expected
                or ie_result.get('extractor_key') != 'Youtube'
                or ie_result.get('availability') != 'public'
                or ie_result.get('age_limit') != 0 or ie_result.get('is_live')
                or ie_result.get('has_drm')):
            raise PermissionError
        return super().process_ie_result(ie_result, download, extra_info)


def run(argv):
    if len(argv) < 2 or argv[-2] != '--':
        raise PermissionError
    key = video_id(argv[-1])
    opts = yt_dlp.parse_options(argv[:-1] + ['https://www.youtube.com/watch?v=' + key])
    settings = opts.ydl_opts
    settings.update(cookiefile=cookie_file(SECRET), allowed_extractors=['Youtube'],
                    cachedir=False, mark_watched=False)
    with PublicVideo(settings) as dl:
        dl.expected = key
        if not any(c.name in {'SAPISID', '__Secure-3PAPISID', '__Secure-1PAPISID'} and not c.is_expired()
                   for c in dl.cookiejar):
            raise RuntimeError('SL_SESSION_EXPIRED')
        return dl.download(opts.urls)


if __name__ == '__main__':
    # Never relay library diagnostics containing session data or media URLs.
    err = os.dup(2)
    with open(os.devnull, 'w') as null:
        os.dup2(null.fileno(), 2)
    try:
        rc = run(sys.argv[1:])
    except (PermissionError, ValueError, OSError):
        rc = 3
    except (Exception, SystemExit) as exc:
        rc = 4 if 'sign in to confirm' in str(exc).lower() else 1
    if rc:
        if rc == 4:
            os.write(err, b'SL_YOUTUBE_DENIED SL_YOUTUBE_LOGIN\n')
            rc = 3
        else:
            os.write(err, b'SL_YOUTUBE_DENIED\n' if rc == 3 else b'SL_YOUTUBE_FAILURE\n')
    sys.exit(rc)
