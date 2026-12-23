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
