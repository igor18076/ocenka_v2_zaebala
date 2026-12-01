# Проверки поверхности безопасности (AC18)

Проверено командами на dev-стенде 2026-11-26. Все утверждения ниже —
фактические ответы сервисов, а не проектные намерения.

## 1. Сетевые порты

| Что | Порт | Привязка | Проверка |
|---|---|---|---|
| Caddy (единственная публичная точка) | 8080 | `0.0.0.0` | `curl http://localhost:8080/healthz` → 200 |
| Core / Control / Market / Valuation | 8081–8084 | `127.0.0.1` | `docker compose ps`, `compose.yaml` |
| Intelligence / Report | 8085–8086 | `127.0.0.1` | то же |
| PostgreSQL / ClickHouse / MinIO / RabbitMQ / Dex | 5432, 8123, 9100, 5672, 5556 | `127.0.0.1` | то же |

`curl http://127.0.0.1:8081/internal/v1/sessions/validate` → 404 без внутреннего
токена (маршрут существует, но защищён `authz.InternalAuth`), т.е. прямой
доступ к internal API не даёт доступа к данным.

## 2. HTTP-заголовки (Caddy)

```
Content-Security-Policy: default-src 'self'; script-src 'self' 'unsafe-inline' 'unsafe-eval';
  style-src 'self' 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self';
  font-src 'self'; object-src 'none'; base-uri 'self'; frame-ancestors 'none'; form-action 'self'
Referrer-Policy: same-origin
X-Content-Type-Options: nosniff
X-Frame-Options: DENY
Permissions-Policy: camera=(), microphone=(), geolocation=()
Server: (удалён)
```

HSTS не выставляется осознанно: dev-стенд работает по `http://localhost`;
в production включается на TLS-терминаторе.

## 3. Метрики и отладка

- `/metrics` → **404** (Caddy), `/debug/pprof/` → **404** (Caddy).
- Внутри сети метрики отдают сервисы на `/metrics`; Prometheus-профиль не
  входит в compose, поэтому наружу ничего не публикуется.
- `/api/v1/internal` → 404 `route_not_found` (внешний API ядра internal-маршруты
  не проксирует).

## 4. Секреты

- `.env`, `infrastructure/identity/dex/config.generated.yaml` — в `.gitignore`,
  в индексе отсутствуют (`git ls-files --error-unmatch .env` → ошибка).
- `.env.example` содержит только пустые/шаблонные значения.
- Пароли в коде не встречаются: поиск по `services/`, `libs/`, `scripts/`
  не находит литералов `change-me`, `password=`, `secret=` (кроме имён
  переменных и тестовых констант в `_test.go`).
- Dev-пользователи Dex используют один пароль из `.env`; в production
  подключается внешний IdP (runbook `IDP_SETUP.md`).

## 5. Аутентификация и авторизация

- Внешний API требует cookie-сессию: `GET /api/v1/me` без сессии → 401.
- Внутренние вызовы — `X-Internal-Token` + `X-Actor-Id`/`X-Tenant-Id`/`X-Roles`
  от core; заголовки от клиента не принимаются (BFF вырезает их).
- `tenant_id` в теле запроса поиска рынка → 422 (scope только из контекста).
- Чужой проект/документ → 404 (не 403), аудит в организации инициатора.

## 6. Что осталось (честно)

- Автоматический сканер секретов (gitleaks/trufflehog) не запускался;
  проверка выполнена ручным поиском и `git ls-files`.
- TLS-терминация и HSTS — задача production-развёртывания, в dev не проверялись.
- Rate limit реализован только базовый (login + общий лимит), расширенный
  лимитер на все маршруты (MS30) не входит в P0.
