# Production-развёртывание (Stage 2, §11.2, LA25)

Документ описывает запуск production-профиля на текущей машине и ограничения
локальной проверки.

## Что отличается от dev

| | dev (`compose.yaml`) | production (`+ compose.production.yaml`) |
|---|---|---|
| Наружу | Caddy 8080 (HTTP) | Caddy 8443→443 (HTTPS), 8080→80 (редирект) |
| Внутренние порты | PostgreSQL/ClickHouse/MinIO/RabbitMQ на 127.0.0.1 | **не публикуются** |
| TLS | нет | `tls internal` (локально) или ACME (домен) |
| Заголовки | базовые | HSTS, X-Content-Type-Options, X-Frame-Options, Referrer-Policy, Permissions-Policy, COOP |
| Лимиты тела | нет | 8 МиБ на API, 2 ГиБ на загрузку документов |
| Rate limit | нет | плагин `caddy-ratelimit`: 200 событий/с на IP (зона `static`) |
| Cookies | без Secure | `SESSION_COOKIE_SECURE=true` |
| Привилегии | обычные | Go/Python-сервисы и Caddy: `no-new-privileges`, `cap_drop: ALL` (Caddy сохраняет `NET_BIND_SERVICE`) |
| Админ-API Caddy | 2019 на localhost | 127.0.0.1:2019 внутри контейнера |

## Запуск

```bash
# .env: PUBLIC_BASE_URL, OIDC_REDIRECT_URL, PROD_SITE_ADDRESS, PROD_HTTPS_PORT
docker compose -f compose.yaml -f compose.production.yaml config >/dev/null   # валидация
docker compose -f compose.yaml -f compose.production.yaml up -d
```

Локальная проверка (без домена):

```bash
PROD_SITE_ADDRESS=localhost PROD_HTTPS_PORT=8443
curl -k https://localhost:8443/healthz     # -> ok
curl -kI https://localhost:8443/           # заголовки: HSTS, X-Frame-Options, ...
```

Caddy с плагином rate_limit собирается из `infrastructure/caddy/Dockerfile.production`
(`xcaddy build --with github.com/mholt/caddy-ratelimit`). Конфигурация проверена:

```bash
docker run --rm -v "$PWD/infrastructure/caddy/Caddyfile.production:/etc/caddy/Caddyfile:ro" \
  ocenka/caddy:production caddy validate --config /etc/caddy/Caddyfile
# -> Valid configuration
```

## Требования production (внешние)

1. **Домен и сертификаты.** `PROD_SITE_ADDRESS=ocenka.example.com`; ACME требует
   доступных 80/443 из интернета. Для внутреннего контура — собственный CA.
2. **Секреты.** Все пароли/токены из `.env` (не коммитятся), генерируются
   `scripts/bootstrap`-подобной командой; dev-пароль OIDC в production не
   используется.
3. **OIDC.** Реальный IdP (Keycloak/Entra/Google) вместо dev-Dex;
   `OIDC_ISSUER`, `OIDC_CLIENT_ID`, `OIDC_CLIENT_SECRET`, `OIDC_REDIRECT_URL`.
4. **Хранилище.** S3-совместимое с поддержкой multipart/presigned; текущий
   `bitnamilegacy/minio` для production не рекомендуется (архивный), замена —
   отдельная задача с проверкой совместимости.
5. **Бэкапы.** `scripts/backup.sh` + внешнее хранилище (см. раздел бэкапов);
   локальный каталог на том же диске не защищает от потери сервера.
6. **Мониторинг.** `compose.monitoring.yaml` в отдельном профиле; алерты
   настроены на SLO и на отказ потребителей RabbitMQ.
7. **Секреты в images.** Сканирование Trivy в CI (CRITICAL) + Gitleaks.

## Ограничения текущей локальной проверки

- Production-профиль **валидирован** (`docker compose config`, `caddy validate`),
  но не запускался одновременно с dev-стеком: на машине 16 ГиБ, второй ClickHouse
  не помещается. Runtime-проверка выполняется отдельным шагом с остановкой dev
  (`docker compose down`, затем production up) и описана в отчёте этапа.
- ACME/HTTPS с реальным доменом не проверялись: нет публичного домена и
  сертификатов. Локально используется `tls internal`.
- Rate limit покрывает общий поток (200 событий/с на IP); отдельная зона для
  логина реализована в приложении: control пишет `login_failures` и блокирует
  перебор на уровне сервиса.
- Публикация 80/443 на нестандартных портах (8080/8443) удобна для локальной
  проверки; в production значения меняются на 80/443.
