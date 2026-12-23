import io
import unittest
from unittest.mock import patch
from zipfile import ZipFile

import tiktok_media as media


class TikTokPhotos(unittest.TestCase):
    def test_allowed(self):
        for url in ('http://a.tiktokcdn.com/x', 'https://a.tiktokcdn.com.evil.example/x',
                    'https://a.tiktokcdn.com@127.0.0.1/x', 'https://127.0.0.1/x'):
            self.assertFalse(media.cdn(url))
        self.assertEqual(media.pictures({'video': {'cover': 'https://a.tiktokcdn.com/x'}}), [])

    @patch('requests.Session')
    def test_zip(self, session):
        urls = ['https://p16.tiktokcdn-eu.com/a', 'https://p16.tiktokcdn.com/b']
        item = {'imagePost': {'images': [{'imageURL': {'urlList': [u]}} for u in urls]}}
        client = session.return_value.__enter__.return_value
        response = client.get.return_value.__enter__.return_value
        response.status_code = 200
        response.raw.read.side_effect = [b'\xff\xd8\xffjpg', b'RIFF1234WEBPdata']
        with ZipFile(io.BytesIO(media.archive(media.pictures(item), 'http://proxy:3128'))) as archive:
            self.assertEqual(archive.namelist(), ['01.jpg', '02.webp'])
            self.assertIsNone(archive.testzip())
        self.assertFalse(client.get.call_args.kwargs['allow_redirects'])
        response.status_code = 403
        with self.assertRaises(ValueError):
            media.archive(media.pictures(item), 'http://proxy:3128')

    @patch('requests.Session')
    def test_select(self, session):
        images = [[f'https://p16.tiktokcdn.com/{i}'] for i in range(1, 4)]
        client = session.return_value.__enter__.return_value
        response = client.get.return_value.__enter__.return_value
        response.status_code = 200
        response.raw.read.return_value = b'\xff\xd8\xffjpg'
        proxy = 'http://proxy:3128'
        self.assertEqual(media.archive(images, proxy, [2]), b'\xff\xd8\xffjpg')
        self.assertEqual(client.get.call_args.args[0], images[1][0])
        with ZipFile(io.BytesIO(media.archive(images, proxy, [1, 3]))) as z:
            self.assertEqual(z.namelist(), ['01.jpg', '03.jpg'])
        for bad in ([], [0], [4], [1, 1], [3, 2]):
            with self.assertRaises(ValueError):
                media.archive(images, proxy, bad)


class TikTokFallback(unittest.TestCase):
    @patch.dict('os.environ', SL_TIKWM='1')
    @patch('requests.Session')
    def test_scope_and_validation(self, session):
        import json
        post = dict(id='123456', privateItem=False, shareEnabled=True,
                    video={'duration': 173}, author={'uniqueId': 'example'})
        result = dict(id='123456', duration=173, play='https://v16m.tiktokcdn-us.com/x/video/y')
        client = session.return_value.__enter__.return_value
        response = client.get.return_value.__enter__.return_value
        response.status_code = 200

        def lookup(item=post, **changes):
            response.raw = io.BytesIO(json.dumps(dict(code=0, data=dict(result, **changes))).encode())
            return media.fallback(item, '123456', 'http://proxy:3128')

        for values in (dict(privateItem=True), dict(shareEnabled=False), dict(imagePost={'images':[1]}),
                       dict(forFriend=True), dict(isProhibited=True)):
            self.assertIsNone(lookup(dict(post, **values)))
        client.get.assert_not_called()
        self.assertEqual(lookup(), result['play'])
        self.assertFalse(client.get.call_args.kwargs['allow_redirects'])
        self.assertEqual(client.get.call_args.kwargs['params']['url'], 'https://www.tiktok.com/@example/video/123456')
        for change in (dict(id='234567'), dict(duration=202), dict(play='https://evil.org/video/x'),
                       dict(play='http://v16.tiktokcdn.com/video/x')):
            self.assertIsNone(lookup(**change))
        response.status_code = 429
        self.assertIsNone(lookup())
