"""Browser integration with a deterministic local HTTP server. Requires Playwright Chromium."""

import http.server
import json
import os
import threading
import time
import urllib.parse as url
from pathlib import Path

from playwright.sync_api import sync_playwright

calls = []
broken = "a" * 32
slow = "b" * 32


class Page(http.server.SimpleHTTPRequestHandler):
    def log_message(self, *a):
        pass

    def do_POST(self):
        q = url.parse_qs(url.urlparse(self.path).query)
        raw = q["url"][0]
        n = int(q["try"][0])
        calls.append(("info", n, raw))
        status = 502 if broken in raw or (("slow" in raw or slow in raw) and n < 1) else 200
        self.send_response(status)
        self.send_header("Content-type", "application/json")
        self.end_headers()
        self.wfile.write(
            json.dumps(
                {"error": "Test failure"}
                if status != 200
                else {
                    "duration": 18.2, "title": "Пример ролика",
                    "formats": [
                        {"format_id": f"m3u8-662-{i}", "height": 368, "ext": "mp4"}
                        for i in range(2)
                    ] if "rutube.ru/" in raw or "r2be.ru/" in raw else []
                }
            ).encode()
        )

    def do_GET(self):
        if not self.path.startswith("/api/v1/video/download"):
            return super().do_GET()
        q = url.parse_qs(url.urlparse(self.path).query)
        n = int(q["try"][0])
        calls.append(("download", n, ""))
        status = [502, 429, 200][min(n, 2)]
        self.send_response(204 if status != 200 else 200)
        self.send_header("X-Frame-Options", "DENY")
        self.send_header("Content-Security-Policy", "default-src 'self'; frame-ancestors 'none'")
        self.send_header(
            "Set-Cookie",
            "sl_"
            + q["receipt"][0]
            + "="
            + str(status)
            + (".1" if status == 429 else "")
            + "; Path=/; SameSite=Strict",
        )
        if status == 200:
            self.send_header("Content-Disposition", 'attachment; filename="test.mp4"')
        self.end_headers()
        if status == 200:
            self.wfile.write(b"test-")
            time.sleep(0.8)
            self.wfile.write(b"payload")


def check_contacts(page, slug):
    addresses = page.locator("a.contact")
    assert addresses.count() > 0, slug
    subjects = []
    for link in addresses.all():
        target = url.urlsplit(link.get_attribute("href"))
        assert link.is_visible() and target.scheme == "mailto", slug
        assert target.path == link.inner_text() == "support@simpleloader.ru"
        if target.query:
            params = url.parse_qs(target.query)
            assert set(params) == {"subject"}
            subjects.extend(params["subject"])
    if slug in ("agreement", "privacy"):
        assert page.locator(".legal-meta a.contact").is_visible()
        assert page.evaluate("""() => [...document.querySelectorAll('nav a')].every(
            a => a.hash && document.getElementById(a.hash.slice(1)))""")
        expected = ({"Обращение правообладателя", "Поддержка SimpleLoader"}
                    if slug == "agreement" else {"Персональные данные"})
        assert set(subjects) == expected
    else:
        assert page.locator(".site-footer a.contact").is_visible()


os.chdir(Path(__file__).resolve().parents[2] / "frontend")
s = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Page)
threading.Thread(target=s.serve_forever, daemon=True).start()
with sync_playwright() as pw:
    b = pw.chromium.launch(executable_path=os.getenv("CHROMIUM_BIN"), headless=True)
    p = b.new_page(viewport=dict(width=1366, height=950))
    p.set_default_timeout(15000)
    errors = []
    downloads = []
    p.on("download", lambda dl: downloads.append(dl))
    p.on("pageerror", lambda e: errors.append(str(e)))
    p.goto(f"http://127.0.0.1:{s.server_port}/")
    p.wait_for_timeout(250)
    print("errors", errors)
    assert p.locator(".row-status").inner_text() == ""
    assert p.locator(".trust-badge").inner_text().strip() == "Безопасно и без регистрации"
    assert p.locator(".topbar a[href='/privacy/']").is_visible()
    assert p.locator(".topbar a[href='/agreement/']").is_visible()
    check_contacts(p, "")
    p.click("#helpButton")
    p.wait_for_function('document.querySelector("#sima img").naturalWidth>0')
    p.click("#sima")
    assert p.locator(".spark").count() > 0
    p.click("#sima")
    p.click("#demoShare")
    p.click("#demoCopy")
    for selector in ("#linkRows .row-input-wrap", ".tour-sample .row-mode-select",
                     ".tour-sample .row-fragment-button", ".tour-sample .row-download-button"):
        p.locator("#guideSpot").wait_for()
        rect = p.locator(selector).bounding_box()
        spot = p.locator("#guideSpot").bounding_box()
        assert abs(spot["x"] + 4 - rect["x"]) <= 1, (selector, spot, rect)
        assert abs(spot["y"] + 4 - rect["y"]) <= 1, (selector, spot, rect)
        assert p.locator("#guideBox").bounding_box()["y"] > spot["y"] + spot["height"]
        p.click("#guideSpot")
    assert not calls and not downloads
    p.locator(".tour-sample").wait_for(state="detached")
    assert not p.locator("#guide").is_visible()
    inp = p.locator("input[type=url]").first
    inp.fill("https://vk.ru/clip-34_12?slow=1")
    inp.blur()
    p.locator(".retry-badge").wait_for()
    assert "2/3" in p.locator(".row-status").inner_text()
    p.locator(".row-status.is-success").wait_for()
    p.click(".row-fragment-button")
    p.click("#fragmentApplyButton")
    original, selection = inp.input_value(), p.locator(".row-fragment-note").inner_text()
    count = len(calls)
    p.click("#helpButton")
    p.click("#guideNext")
    p.click("#guideNext")
    p.click("#guideNext")
    p.click("#guideBack")
    p.keyboard.press("Escape")
    p.locator(".tour-sample").wait_for(state="detached")
    assert inp.input_value() == original and p.locator(".row-fragment-note").inner_text() == selection
    assert len(calls) == count
    p.click("#addLinkButton")
    assert p.locator("#formMessage").inner_text() == ""
    assert p.locator(".row-status").last.inner_text() == ""
    p.locator(".row-remove-button").last.click()
    p.click(".row-fragment-button")
    p.click("#fragmentClearButton")
    assert (
        not p.locator("#fragmentDialog").is_visible()
        and not p.locator(".row-fragment-note").is_visible()
    )
    with p.expect_download(timeout=18000) as ev:
        p.click(".row-download-button")
    assert Path(ev.value.path()).read_bytes() == b"test-payload"
    p.locator(".row-status.is-success").wait_for()
    assert [x[1] for x in calls if x[0] == "download"] == [0, 1, 2], calls
    assert len(downloads) == 1
    print("download retries OK", calls, flush=True)
    for w in [980, 768, 620, 520, 390, 360, 320]:
        p.set_viewport_size(dict(width=w, height=880))
        assert not p.evaluate(
            "Array.from(document.querySelectorAll('.link-row-main button,.links-footer-right button')).filter(e=>e.scrollWidth>e.clientWidth+1).map(e=>e.className)"
        ), w
        assert p.evaluate("document.documentElement.scrollWidth") <= w
    p.click("#clearButton")
    assert inp.input_value() == ""
    p.evaluate(
        "window.originalSetTimeout=window.setTimeout;window.setTimeout=(fn,t,...args)=>window.originalSetTimeout(fn,t>=2000?320:t,...args)"
    )
    inp.fill("https://www.rutube.ru/video/3eac3b4561676c17df9132a9a1e62e3e/?pl_id=4")
    inp.blur()
    p.locator(".row-status.is-success").wait_for()
    assert p.locator(".row-quality-select option").count() == 2
    assert calls[-1][2] == "https://rutube.ru/video/3eac3b4561676c17df9132a9a1e62e3e/"
    inp.fill("https://r2be.ru/AbC123x?r=wd")
    inp.blur()
    p.locator(".row-status.is-success").wait_for()
    assert calls[-1][2] == "https://r2be.ru/AbC123x"
    assert p.locator(".row-quality-select option").count() == 2
    registry = json.loads(Path("../backend/internal/platforms/hosts.json").read_text())
    assert set(p.locator("[data-source-hosts]").get_attribute("data-source-hosts").split()) == {h for group in registry.values() for h in group}
    for path in ["ru.pinterest.com/pin/664281013778109217/", "vk.cc/Abc123", "www.youtube-nocookie.com/embed/YE7VzlLtp-4", "player.twitch.tv/?video=v635475444", "www.instagram.com/share/reel/BAj5VoTnrS", "www.tiktokv.com/share/video/6748451240264420610", "rutube.ru/video/embed/6722881"]:
        inp.fill("https://" + path)
        inp.blur()
        p.locator(".row-status.is-success").wait_for()
        assert calls[-1][2].startswith("https://" + path.split("/")[0] + "/"), calls[-1]
    count = len(calls)
    for bad in ["https://r2be.ru/", "https://r2be.ru.example.org/AbC123x", "https://ok.ru/video/34", "https://rutube.ru/channel/123/", "https://rutube.ru.example.org/video/" + slow]:
        inp.fill(bad)
        inp.blur()
        p.locator(".row-status.is-error").wait_for()
        assert len(calls) == count
    inp.fill(f"https://m.rutube.ru/shorts/{broken}/?share=1#time")
    inp.blur()
    p.locator(".row-status.is-error").wait_for()
    assert "3/3" in p.locator(".row-status").inner_text()
    assert [x[1] for x in calls if broken in x[2]] == [0, 1, 2], calls
    inp.focus()
    inp.blur()
    p.wait_for_timeout(380)
    assert len([x for x in calls if broken in x[2]]) == 3
    print("exhaustion OK", p.locator(".row-status").inner_text())
    assert calls[-1][2] == f"https://rutube.ru/video/{broken}/"
    inp.fill(f"https://rutube.ru/play/embed/{slow}")
    inp.blur()
    p.locator(".retry-badge").wait_for()
    p.click("#clearButton")
    p.wait_for_timeout(300)
    assert inp.input_value() == ""
    for path in [x.parent for x in Path(".").rglob("index.html")]:
        if str(path) == ".":
            continue
        p.goto(f"http://127.0.0.1:{s.server_port}/" + str(path) + "/")
        assert p.locator("h1").count() == 1
        assert p.locator("a[href='/ok/']").count() == 0
        check_contacts(p, str(path))
        if str(path) == "rutube":
            assert "RUTUBE" in p.locator("h1").inner_text()
            logo = p.locator(".platform-item[aria-current='page'][href='/rutube/'] img")
            logo.scroll_into_view_if_needed()
            logo.evaluate("el => el.decode()")
            assert logo.evaluate("el => el.naturalWidth > 0")
        assert p.evaluate("document.documentElement.scrollWidth") <= 320, path
    print("pages and reset OK", errors)
    assert not errors
    b.close()
