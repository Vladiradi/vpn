FROM nginx:1.29.3-alpine

COPY nginx.conf /etc/nginx/conf.d/default.conf
COPY index.html 404.html styles.css site.js favicon.svg robots.txt /usr/share/nginx/html/

EXPOSE 80
