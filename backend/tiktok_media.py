"""TikTok web post metadata and bounded, in-memory photo archives."""
import io
import json
import os
import re
import sys
import urllib.parse
import zipfile

from yt_dlp.extractor.tiktok import TikTokIE, TikTokVMIE
import yt_dlp

MAX = 48 << 20


def cdn(url):
    if not isinstance(url, str) or re.search(r'[\\\x00-\x20]', url):
        return False
    parsed = urllib.parse.urlsplit(url)
    return (parsed.scheme == 'https' and parsed.netloc == parsed.hostname
            and parsed.hostname.endswith(('.tiktokcdn.com', '.tiktokcdn-eu.com', '.tiktokcdn-us.com')))


def pictures(item):
    images = (item.get('imagePost') or {}).get('images') or []
    if not 1 <= len(images) <= 35:
        return []
    result = []
    for image in images:
        urls = []
        for key in ('imageURL', 'displayImage', 'imageUrl'):
            field = image.get(key) or {}
            if isinstance(field, dict):
                urls.extend(u for u in field.get('urlList', []) if cdn(u))
        if not urls:
            return []
        result.append(list(dict.fromkeys(urls))[:3])
    return result


def extension(data):
    if data.startswith(b'\xff\xd8\xff'):
        return 'jpg'
    if data.startswith(b'\x89PNG\r\n\x1a\n'):
        return 'png'
    if data[:4] == b'RIFF' and data[8:12] == b'WEBP':
        return 'webp'
    if data[4:12] in (b'ftypavif', b'ftypavis'):
        return 'avif'
    return ''


def archive(images, proxy, selected=None):
    import requests
    if not proxy.startswith('http://') or not images:
        raise ValueError('missing proxy or photos')
    indices = selected if selected is not None else list(range(1, len(images) + 1))
    if not indices or indices != sorted(set(indices)) or indices[0] < 1 or indices[-1] > len(images):
        raise ValueError('invalid selection')
    buf = io.BytesIO()
    with requests.Session() as client, zipfile.ZipFile(buf, 'w') as package:
        client.trust_env = False
        client.proxies = {'https': proxy}
        client.headers.update({'Referer': 'https://www.tiktok.com/', 'Accept-Encoding': 'identity'})
        for number in indices:
            urls = images[number - 1]
            for url in urls:
                try:
                    with client.get(url, stream=True, allow_redirects=False, timeout=(5, 12)) as r:
                        if r.status_code != 200:
                            continue
                        data = r.raw.read((10 << 20) + 1)
                        ext = extension(data)
                        if not ext or len(data) > 10 << 20:
                            continue
                        if buf.tell() + len(data) > MAX - 8192:
                            raise ValueError('archive too large')
                        if selected is not None and len(indices) == 1:
                            return data
                        package.writestr(f'{number:02}.{ext}', data)
                        break
                except (requests.RequestException, OSError):
                    continue
            else:
                raise ValueError('photo unavailable')
    return buf.getbuffer()


def fallback(item, video_id, proxy):
    """Only public video posts, only the matching TikTok CDN media URL."""
    if (os.getenv('SL_TIKWM') != '1' or not proxy.startswith('http://')
            or item.get('privateItem') is not False or item.get('isProhibited')
            or item.get('forFriend') or item.get('imagePost') or not item.get('shareEnabled')
            or str(item.get('id')) != video_id or not re.fullmatch(r'[0-9]{5,24}', video_id)):
        return None
    try:
        import requests
        author = item['author']['uniqueId']
        video = item['video']
        duration = int(video['duration'])
        if duration <= 0 or not re.fullmatch(r'[a-zA-Z0-9._-]{1,64}', author):
            return None
        page = f'https://www.tiktok.com/@{author}/video/{video_id}'
        with requests.Session() as client:
            client.trust_env = False
            client.verify = os.environ.get("SSL_CERT_FILE") or True
            client.proxies = {'https': proxy}
            with client.get('https://www.tikwm.com/api/', params={'url': page},
                            headers={'Accept-Encoding': 'identity'}, stream=True,
                            timeout=(6, 14), allow_redirects=False) as response:
                if response.status_code != 200:
                    return None
                raw = response.raw.read(262145)
                if len(raw) > 262144:
                    return None
        payload = json.loads(raw)
        data = payload['data']
        if (payload.get('code') != 0 or str(data['id']) != video_id
                or abs(int(data['duration']) - duration) > 2):
            return None
        url = data['play']
        if not cdn(url):
            return None
        parsed = urllib.parse.urlsplit(url)
        if ('/video/' not in parsed.path or parsed.fragment or len(url) > 8192
                or not re.fullmatch(r'[a-z0-9.-]+', parsed.hostname)):
            return None
        return url
    except Exception:
        # A provider failure must not discard the original audio.
        return None


def run():
    action = sys.argv[1]
    want_zip = action == 'photos'
    del sys.argv[1]
    proxy = sys.argv[sys.argv.index('--proxy') + 1] if "--proxy" in sys.argv else os.getenv("HTTPS_PROXY", "")
    original = TikTokIE._parse_aweme_video_web
    redirect = TikTokVMIE._real_extract

    def short(self, url):
        result = redirect(self, url)
        result['url'] = result['url'].replace('/photo/', '/video/', 1)
        return result

    def parse(self, item, webpage_url, video_id, *args, **kwargs):
        if str(item.get('id')) != video_id:
            return original(self, item, webpage_url, video_id, *args, **kwargs)
        images = pictures(item)
        if want_zip:
            choice = os.getenv('SL_TIKTOK_PICK', '')
            indices = [int(n) for n in choice.split(',')] if choice else None
            sys.stdout.buffer.write(archive(images, proxy, indices))
            raise SystemExit(0)
        info = original(self, item, webpage_url, video_id, *args, **kwargs)
        formats = info.get('formats') or []
        if not images and not any(f.get('vcodec') != 'none' for f in formats):
            media = fallback(item, video_id, proxy)
            if media:
                enriched = dict(item, video=dict(item['video'], playAddr=media))
                return original(self, enriched, webpage_url, video_id, *args, **kwargs)
        if action == 'stream' or (not images and any(f.get('vcodec') != 'none' for f in formats)):
            return info
        audio = any(f.get('vcodec') == 'none' for f in formats)
        if not images and not audio:
            return info
        print(json.dumps(dict(id=video_id, webpage_url=webpage_url,
                              title=info.get('title') or 'TikTok',
                              sl_photos=len(images), sl_audio=audio,
                              sl_previews=[urls[0] for urls in images])))
        raise SystemExit(0)

    TikTokIE._parse_aweme_video_web = parse
    TikTokVMIE._real_extract = short
    yt_dlp.main()


if __name__ == '__main__':
    try:
        run()
    except Exception:
        sys.exit('TikTok media unavailable')
