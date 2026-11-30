# Decoy Site

Самодостаточный статический сайт для `decoy-site` на VPN-ноде. Образ содержит nginx и весь контент; внешние CDN, шрифты, скрипты и runtime-зависимости не используются.

## Состав

- `index.html`, `styles.css`, `site.js` — лендинг независимой ландшафтной студии;
- `404.html`, `favicon.svg`, `robots.txt` — стандартные элементы сайта;
- `nginx.conf` — HTTP/80, запрет directory listing, скрытых файлов и методов кроме GET/HEAD, базовые security headers;
- `Dockerfile` — pinned `nginx:1.29.3-alpine` и копирование версионируемого контента в образ.

## Проверка

```bash
docker build -t decoy-site:local ./decoy-site
docker run --rm -p 127.0.0.1:8088:80 decoy-site:local
curl -I http://127.0.0.1:8088/
```

В Compose порт не публикуется: XRay обращается к сайту по внутреннему адресу `decoy-site:80`. Сайт не содержит ссылок на панель или VPN. Поведение публичного REALITY fallback необходимо отдельно проверять интеграционным тестом ноды; успешный ответ nginx сам по себе такую проверку не заменяет.
