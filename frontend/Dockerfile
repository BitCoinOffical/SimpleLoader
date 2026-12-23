FROM nginx:1.30.9-alpine

RUN mkdir -p /tmp && chown -R 101:101 /tmp

COPY nginx.conf /etc/nginx/nginx.conf
COPY favicon.ico icon-192.png apple-touch-icon.png /usr/share/nginx/html/
COPY index.html styles.css app.js guide.js metrika.js logo-mark.png robots.txt sitemap.xml yandex_dcc05eb40dc87cf4.html /usr/share/nginx/html/
COPY platforms/ /usr/share/nginx/html/platforms/

USER 101:101

EXPOSE 8080
COPY youtube/ /usr/share/nginx/html/youtube/
COPY tiktok/ /usr/share/nginx/html/tiktok/
COPY instagram/ /usr/share/nginx/html/instagram/
COPY vk/ /usr/share/nginx/html/vk/
COPY pinterest/ /usr/share/nginx/html/pinterest/
COPY twitch/ /usr/share/nginx/html/twitch/
COPY sima/ /usr/share/nginx/html/sima/
COPY rutube/ /usr/share/nginx/html/rutube/
COPY vk-clips/ /usr/share/nginx/html/vk-clips/
COPY phone/ /usr/share/nginx/html/phone/
COPY computer/ /usr/share/nginx/html/computer/
COPY mp3/ /usr/share/nginx/html/mp3/
COPY fragment/ /usr/share/nginx/html/fragment/
COPY privacy/ /usr/share/nginx/html/privacy/
COPY agreement/ /usr/share/nginx/html/agreement/
