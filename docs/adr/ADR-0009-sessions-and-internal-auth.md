# ADR-0009: Серверные сессии в control, cookie на core, служебный токен внутри

**Статус:** принято  
**Дата:** 2026-11-25

**Контекст:** ТЗ §4.2, §5, §9: OIDC Authorization Code + PKCE, не передавать
токены в URL, `X-Tenant-Id` из интернета не доверять, внутренние маршруты
недоступны снаружи, межсервисная аутентификация обязательна.

**Решение:**
1. **Пользовательская сессия.** Core инициирует OIDC (state + PKCE verifier в
   подписанной HttpOnly cookie), обменивает код, затем создаёт сессию в control
   (`POST /internal/v1/sessions`). Control хранит только sha256-хеш токена сессии;
   core получает сам токен один раз и кладёт его в cookie `ocenka_session`
   (HttpOnly, SameSite=Lax, Secure по env, Path=/).
2. **Активная организация** хранится в записи сессии (`control.sessions.tenant_id`)
   и меняется только через `POST /api/v1/me/active-organization` при подтверждённом
   членстве.
3. **Проверка на каждый запрос:** core вызывает `POST /internal/v1/sessions/validate`
   и получает actor/tenant/roles/permissions/entitlement. Отзыв сессии
   (logout, отключение пользователя, отзыв лицензии) действует на новые запросы
   и скачивания.
4. **Межсервисные вызовы:** `Authorization: Bearer $INTERNAL_SERVICE_TOKEN` +
   заголовки `X-Actor-Id`, `X-Tenant-Id`, `X-Roles`, `X-Permissions`,
   `X-Caller-Service`, `X-Request-Id`. Внутренние сервисы не публикуются наружу
   (Caddy проксирует только `/api/*` и `/dex/*`), сеть `data` изолирована.
5. **JWT для внутренних сервисов не выдаётся** (не нужен: доверенный контур +
   общий секрет); для production рекомендуется mTLS — задокументировано как
   улучшение, не как выполненное.

**Ограничения (честно):** общий служебный токен не даёт per-service audience;
это компенсируется сетевой изоляцией и тем, что `X-Tenant-Id` заполняет только
core после проверки сессии. mTLS/SPIFFE — задача следующего этапа.
