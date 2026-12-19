FROM nginx:1.30.9-alpine

RUN mkdir -p /tmp && chown -R 101:101 /tmp

COPY nginx.conf /etc/nginx/nginx.conf
COPY index.html styles.css app.js logo-mark.png robots.txt sitemap.xml /usr/share/nginx/html/
COPY platforms/ /usr/share/nginx/html/platforms/

USER 101:101

EXPOSE 8080
COPY youtube/ /usr/share/nginx/html/youtube/
COPY tiktok/ /usr/share/nginx/html/tiktok/
COPY instagram/ /usr/share/nginx/html/instagram/
COPY vk/ /usr/share/nginx/html/vk/
COPY pinterest/ /usr/share/nginx/html/pinterest/
COPY twitch/ /usr/share/nginx/html/twitch/
