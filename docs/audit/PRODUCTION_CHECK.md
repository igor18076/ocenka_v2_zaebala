# Production-профиль: результаты проверки (LA25)

Дата: 2026-11-27. Машина: 12 CPU, 16 ГиБ под контейнеры. Проверка выполнялась
**вживую**: dev-стек остановлен, поднят `docker compose -f compose.yaml -f
compose.production.yaml up -d`, затем проверки и возврат dev-стека.

## 1. Что проверено и результат

| Проверка | Команда | Результат |
|---|---|---|
| HTTPS отвечает | `curl -k https://localhost:8443/healthz` | **200** |
| HTTP → HTTPS | `curl -I http://localhost:8080/` | **308** (Location: https://localhost/) |
| HSTS | заголовки ответа | `Strict-Transport-Security: max-age=31536000; includeSubDomains` |
| Прочие заголовки | | `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy`, `Permissions-Policy`, `Cross-Origin-Opener-Policy` |
| Заголовок Server скрыт | | отсутствует |
| API без сессии | `curl -k https://localhost:8443/api/v1/me` | **401** |
| Внутренние порты | проверка 5432, 9000, 5672, 8081–8086 | **закрыты** (не публикуются) |
| Публикуются только Caddy | compose config | 8080→80, 8443→443 |
| Конфигурация Caddy | `caddy validate` | **Valid configuration** |
| Rate limiting | Node-генератор: 3000 запросов, 64 параллельно | **подтверждено**: 1843 запроса/с, **400 ответов 200 и 2600 ответов 429** |

Запуск:

```bash
PUBLIC_BASE_URL=https://localhost:8443 \
OIDC_REDIRECT_URL=https://localhost:8443/api/v1/auth/callback \
OIDC_ISSUER=http://localhost:8080/dex OIDC_INTERNAL_BASE=http://dex:5556 \
PROD_SITE_ADDRESS=localhost PROD_HTTPS_PORT=8443 PROD_HTTP_PORT=8080 \
docker compose -f compose.yaml -f compose.production.yaml up -d
```

## 2. Найденные и исправленные дефекты production-профиля

1. **API возвращал 502.** Core не мог пройти OIDC discovery: `OIDC_INTERNAL_BASE`
   указывал на `http://web:8080`, а в production web отдаёт HTTPS и отвечает
   308-редиректом на внутренний HTTP. Добавлено в `compose.production.yaml`:
   - `OIDC_INTERNAL_BASE` (по умолчанию `http://dex:5556`) — discovery идёт
     напрямую в Dex;
   - `OIDC_ISSUER` — обязательный параметр, должен совпадать с публичным адресом.
   После этого core поднимается healthy, API отвечает 401 вместо 502.
2. **`order rate_limit before reverse_proxy`** не гарантировал выполнение
   лимитера: обработчики `respond`/`file_server` могли отдать ответ раньше.
   Заменено на `order rate_limit first`.

## 3. Rate limiting подтверждён

Конфигурация `rate_limit` (`zone static`, 200 событий/с на IP, `order rate_limit
first`) проверена реальной нагрузкой. Генератор — `scripts/rate-limit-check.mjs`
на Node с keep-alive (curl даёт только ~11 запросов/с из-за TLS-хендшейка на
каждый запрос, поэтому его недостаточно):

```
3000 запросов, 64 параллельно, elapsed 1628 мс => 1843 запроса/с
200: 400   (пропущено в пределах зоны)
429: 2600  (ограничено)
ошибок: 0
```

Это ровно ожидаемое поведение зоны 200 событий/с: за ~1,6 с пропущено около 400
запросов (200/с × 2 с окна с учётом старта), остальные ограничены. Отчёт:
`.cache/rate-limit-check.json`, запуск:

```bash
node scripts/rate-limit-check.mjs --url https://localhost:8443/healthz \
  --requests 3000 --concurrency 64
```

Дополнительно login-эндпоинт защищён на уровне приложения: control пишет
`login_failures` и блокирует перебор.

## 4. Что требуется для реального production

1. Домен + сертификаты ACME (`PROD_SITE_ADDRESS=ocenka.example.com`, 80/443 из
   интернета) либо собственный CA.
2. Production-конфигурация Dex/Keycloak с issuer = `https://<домен>/dex` и
   redirect URI `https://<домен>/api/v1/auth/callback` (в проверке использовался
   dev-Dex с issuer `http://localhost:8080/dex` — вход через браузер в этом
   режиме не проверялся).
3. Реальный IdP, секреты из защищённого хранилища, внешнее S3, внешние бэкапы.
4. Нагрузочный инструмент для подтверждения rate limiting.
