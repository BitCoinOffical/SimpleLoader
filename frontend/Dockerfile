FROM nginx:1.30.9-alpine

RUN mkdir -p /tmp && chown -R 101:101 /tmp

COPY nginx.conf /etc/nginx/nginx.conf
COPY index.html styles.css app.js logo-mark.png /usr/share/nginx/html/
COPY platforms/ /usr/share/nginx/html/platforms/

USER 101:101

EXPOSE 8080
