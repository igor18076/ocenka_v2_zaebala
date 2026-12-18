# Runbook: настройка OIDC-провайдера (Dex / Keycloak)

## Dev (Dex)

1. `make bootstrap` создаёт `.env` и
   `infrastructure/identity/dex/config.generated.yaml`:
   - issuer `http://localhost:8080/dex` (через Caddy, единый origin);
   - static client `ocenka-web` с секретом из `.env`;
   - dev-пользователи с bcrypt-хешем пароля `OIDC_DEV_USER_PASSWORD`:
     `appraiser@`, `reviewer@`, `orgadmin@`, `platform@`, `appraiser2@ocenka.local`.
     `reviewer@ocenka.local` — бывший рецензент; после миграции control
     `0006_three_roles.sql` его роль — `appraiser` в обеих организациях
     (учётная запись сохранена).
2. Запуск: `docker compose up -d dex` (или `make up`).
3. Проверка discovery:
   ```bash
   curl -s http://localhost:8080/dex/.well-known/openid-configuration | head
   ```
4. Вход: открыть `http://localhost:8080/`, нажать «Войти» → редирект на Dex.

**Важно:** роли хранятся в `control`, а не в IdP. Dex отвечает только за
аутентификацию; сотрудник и лицензия назначаются в организации.

## Production (любой OIDC-провайдер)

1. Создать confidential client с redirect URI
   `https://<host>/api/v1/auth/callback`, scopes `openid profile email groups`.
2. Задать в secret-хранилище: `OIDC_ISSUER`, `OIDC_CLIENT_ID`,
   `OIDC_CLIENT_SECRET`, `OIDC_REDIRECT_URL`, `PUBLIC_BASE_URL` (https).
3. Включить `SESSION_COOKIE_SECURE=true` (cookie только по HTTPS).
4. Caddy: TLS-сертификаты (`tls` в Caddyfile) и HSTS.
5. Проверить: discovery, вход, выход, отзыв сессии, истечение токена.

## Замена Dex на Keycloak

Код не меняется (стандартный OIDC discovery). Достаточно:
- realm + client (confidential, PKCE);
- пользователи/группы в Keycloak или федерация с корпоративным IdP;
- `OIDC_ISSUER=https://<keycloak>/realms/<realm>`;
- issuer должен совпадать с `iss` в токене (иначе проверка подписи/issuer упадёт).

## Отзыв доступа

- Выход: `POST /api/v1/auth/logout` — сессия помечается revoked в `control`.
- Отключение сотрудника: `control` деактивирует членство и отзывает все сессии;
  действует на новые запросы и скачивания файлов.
- Отзыв лицензии: защищённые операции начинают отклоняться с `license_required`.

## Диагностика

| Симптом | Причина | Действие |
|---|---|---|
| `invalid_client` | неверный `OIDC_CLIENT_SECRET` | сверить `.env` и клиент в IdP |
| `redirect_uri_mismatch` | URI не совпадает точно | сверить схему/хост/путь |
| `token verification failed` | issuer в токене ≠ `OIDC_ISSUER` | исправить issuer (частая ошибка — префикс пути) |
| бесконечный редирект | cookie не ставится (Secure на http) | `SESSION_COOKIE_SECURE=false` в dev |
