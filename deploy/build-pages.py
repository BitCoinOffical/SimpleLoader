"""Regenerate the public HTML files. No runtime framework or build service."""

import json
from legal import render_documents
from html import escape
from pathlib import Path
from string import Template

base = Path(__file__).resolve().parent
web = base.parent / "frontend"
root = "https://simpleloader.ru/"
registry = json.loads((base.parent / "backend/internal/platforms/hosts.json").read_text())
source_hosts = " ".join(host for group in registry.values() for host in group)
template = Template((base / "page-template.html").read_text())
platforms = {
    "youtube": "YouTube",
    "tiktok": "TikTok",
    "instagram": "Instagram",
    "vk": "VK Видео",
    "vk-clips": "VK Клипы",
    "rutube": "RUTUBE",
    "pinterest": "Pinterest",
    "twitch": "Twitch",
}
links = {
    "": "Скачать видео по ссылке",
    "phone": "На телефон",
    "computer": "На компьютер",
    "mp3": "Аудио MP3",
    "fragment": "Фрагмент",
}
pages = {
    "": (
        "Скачать видео",
        "по ссылке бесплатно",
        "Скачивай видео онлайн на телефон или компьютер. Выбери качество, сохрани MP3 или вырежи отрывок без регистрации на Simple Loader.",
        "Как скачать видео по ссылке?",
        "Скопируй адрес открытой публикации и вставь его в поле выше. Когда появится название, выбери видео или MP3 и нажми кнопку скачивания. До трёх ссылок можно собрать в один ZIP.",
    ),
    "youtube": (
        "Скачать видео",
        "с YouTube",
        "Вставь ссылку на ролик с Ютуба или YouTube Shorts. Выбери доступное качество, MP3 или нужный отрывок.",
        "Как выбрать качество на YouTube?",
        "Открой отдельное видео и выбери «Поделиться». Вставь скопированную ссылку, дождись списка форматов и выбери разрешение. Для высокого качества сервису иногда приходится соединять звук и картинку, поэтому запуск занимает больше времени.",
    ),
    "vk": (
        "Скачать видео из ВК",
        "по ссылке",
        "Сохрани доступное видео ВКонтакте с vk.ru, vk.com или vkvideo.ru. Можно выбрать видео целиком, фрагмент или звук MP3.",
        "Где найти ссылку на VK Видео?",
        "Открой запись в плеере и нажми «Поделиться». Скопируй адрес конкретной записи. Если открывается лента, проверь, что в ссылке указан выбранный ролик. Для вертикальных роликов есть отдельная страница VK Клипов.",
    ),
    "vk-clips": (
        "Скачать VK Клипы",
        "по ссылке",
        "Скачай отдельный клип ВКонтакте на телефон или компьютер. Вставь прямую ссылку или адрес ленты с выбранным клипом.",
        "Почему ссылка на ленту не подходит?",
        "Общая лента показывает разные клипы. Открой нужный клип, нажми «Поделиться» и скопируй ссылку. В ней обычно есть слово clip и номер ролика. Для музыки из видео выбери MP3.",
    ),
    "rutube": (
        "Скачать видео",
        "с RUTUBE по ссылке",
        "Скачай видео с Рутуба на телефон или компьютер. Сохрани ролик целиком, вырежи фрагмент или скачай аудио в MP3.",
        "Как скачать видео или Shorts с RUTUBE?",
        "Открой публичный ролик на RUTUBE, нажми «Поделиться» и скопируй ссылку. Вставь её в поле выше. Подойдут и короткие ссылки r2be.ru. Для отрывка нажми «Выбрать фрагмент», а для звука выбери MP3.",
    ),
    "instagram": (
        "Скачать видео",
        "из Instagram",
        "Вставь ссылку на открытое видео или Reels из Инстаграма. Сохрани ролик целиком или выбери часть записи.",
        "Как скачать Reels со звуком?",
        "Открой ролик, нажми на значок отправки и выбери «Копировать ссылку». Для видео со звуком оставь режим «Видео». Если доступ к звуку ограничен или в ролике нет звуковой дорожки, MP3 получить не удастся.",
    ),
    "pinterest": (
        "Скачать видео",
        "с Pinterest",
        "Сохрани видеопин с Пинтерест по ссылке pinterest.com или pin.it. Можно скачать целый ролик, отрывок или MP3.",
        "Как отличить видеопин от картинки?",
        "Открой пин и проверь, что у него есть воспроизведение. Скопируй ссылку на сам пин через меню «Поделиться». Адрес доски с несколькими публикациями не указывает на конкретное видео.",
    ),
    "tiktok": (
        "Скачать видео",
        "из TikTok",
        "Вставь ссылку на видео из ТикТока, в том числе короткую ссылку vt.tiktok.com. Сохрани видео или аудио MP3.",
        "Как сохранить звук из TikTok?",
        "Скопируй адрес ролика через меню «Поделиться» и выбери MP3. Сервис сначала ищет аудиодорожку самого ролика. Если нужна только часть звука, выбери границы в редакторе и прослушай результат.",
    ),
    "twitch": (
        "Скачать видео",
        "с Twitch",
        "Вставь ссылку на запись трансляции или клип Twitch. Выбери отрывок из длинной записи или сохрани звук в MP3.",
        "Как вырезать момент стрима?",
        "Дождись завершения трансляции и открой её запись. Нажми «Выбрать фрагмент» и задай начало и конец в часах, минутах и секундах. Предпросмотр показывает первые 30 секунд отрывка.",
    ),
    "phone": (
        "Скачать видео",
        "на телефон",
        "Сохрани видео по ссылке на Android или iPhone через браузер. Приложение Simple Loader устанавливать не нужно.",
        "Где найти файл на телефоне?",
        "Открой список загрузок браузера. На Android проверь папку Download, на iPhone — раздел «Загрузки» в приложении «Файлы». Если ролик не появился в галерее, открой файл и посмотри доступные действия в меню «Поделиться».",
    ),
    "computer": (
        "Скачать видео",
        "на компьютер",
        "Сохрани видео с сайта по ссылке в браузере. Выбери качество или собери до трёх записей в один архив.",
        "Как скачать несколько видео сразу?",
        "Скопируй до трёх ссылок, каждую с новой строки. Вставь их в первое поле, дождись проверки и нажми «Скачать всё». Открой ZIP в папке загрузок. Если внутри есть download-errors.txt, в нём указаны файлы, которые нужно проверить.",
    ),
    "mp3": (
        "Скачать аудио",
        "из видео в MP3",
        "Вставь ссылку на видео и выбери формат MP3. Можно сохранить всю аудиодорожку или вырезать короткий отрывок.",
        "Что делать, если нужен только звук?",
        "Справа от ссылки переключи «Видео» на MP3. Выбор разрешения исчезнет. Нажми «Скачать MP3» и дождись завершения в браузере. Для роликов без аудиодорожки этот режим недоступен.",
    ),
    "fragment": (
        "Скачать фрагмент",
        "видео по ссылке",
        "Отметь начало и конец записи, проверь отрывок и скачай выбранную часть как видео или MP3.",
        "Как изменить границы фрагмента?",
        "Нажми «Изменить фрагмент». Например, чтобы получить десять секунд с начала второй минуты, задай 01:00 и 01:10. Проверь предпросмотр и нажми «Использовать фрагмент». Вернуть всю запись можно кнопкой «Убрать фрагмент» в редакторе.",
    ),
}
footer = """<footer class="site-footer"><a class="footer-brand" href="/">simpleloader</a>
    <a href="/agreement/">Пользовательское соглашение</a>
    <a href="/privacy/">Политика конфиденциальности</a>
    <span>По вопросам работы сайта <span class="contact" title="Контакт появится позже">Связаться со мной · simpleloader.ru</span></span></footer>"""


def route(key):
    return "/" + key + "/" if key else "/"


for slug, (top, bottom, description, question, answer) in pages.items():
    path = web / slug
    path.mkdir(exist_ok=True)
    title = top + " " + bottom
    canonical = root.rstrip("/") + route(slug)
    cards = []
    for key, label in platforms.items():
        ext = {"rutube": "svg", "vk-clips": "webp"}.get(key, "png")
        active = ' aria-current="page"' if key == slug else ""
        cards.append(
            f'          <a class="platform-item" href="/{key}/"{active}><img class="platform-logo" src="/platforms/{key}.{ext}" alt="" width="64" height="64" loading="lazy" decoding="async"><span>{label}</span></a>'
        )
    schema = json.dumps(
        {
            "@context": "https://schema.org",
            "@type": "WebPage" if slug else "WebSite",
            "url": canonical,
            "inLanguage": "ru",
            "name": title,
            "description": description,
        },
        ensure_ascii=False,
    )
    related = "".join(
        f'<a href="{route(k)}">{label}</a>' for k, label in links.items() if k != slug
    )
    html = template.substitute(
        source_hosts=escape(source_hosts),
        title=escape(title),
        canonical=canonical,
        description=escape(description),
        schema=schema,
        top=top,
        bottom=bottom,
        intro=f'<p class="platform-description">{description}</p>' if slug else "",
        question=question,
        answer=answer,
        links=related,
        platforms="\n".join(cards),
        guide=(base / "guide.html").read_text().rstrip(),
        footer=footer,
    )
    (path / "index.html").write_text("\n".join(line.rstrip() for line in html.splitlines()) + "\n")
(web / "sitemap.xml").write_text(
    '<?xml version="1.0" encoding="UTF-8"?>\n<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">\n'
    + "".join(
        f"  <url><loc>{root.rstrip('/')}{route(k)}</loc></url>\n" for k in [*pages, "privacy", "agreement"]
    )
    + "</urlset>\n"
)

brand = template.template.split('<header class="topbar">', 1)[1].split('<nav class="doc-links"', 1)[0].strip()
render_documents(web, root, brand)
