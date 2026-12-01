# ADR-0004: Dex как внешний OIDC-провайдер для dev и production

**Статус:** принято  
**Дата:** 2026-11-25

**Контекст:** ТЗ §4.2 требует OIDC login/logout с проверкой подписи, issuer,
audience, срока действия и безопасным отзывом сессии; локальный dev realm с
тестовыми пользователями без production-паролей. Писать собственный
криптографический протокол запрещено.

**Решение:** использовать Dex (`ghcr.io/dexidp/dex:v2.41.1`) как OIDC-провайдер.
- issuer: `http://localhost:8080/dex` (dev), проксируется Caddy — единый origin,
  поэтому cookie и `redirect_uri` согласованы и нет CORS-проблем.
- статический клиент `ocenka-web` (confidential, secret из `.env`);
- dev-пользователи — `staticPasswords` с bcrypt-хешами, которые генерирует
  `make bootstrap` (хеш одного dev-пароля на всех тестовых пользователей);
- роли/членство/лицензии живут в `control`, а не в IdP: IdP отвечает только за
  аутентификацию.

**Почему не Keycloak:** Keycloak — более тяжёлый (JVM, ~1 ГБ RAM, долгий старт)
и требует realm-import; для dev-окружения и явного разделения
«аутентификация в IdP / авторизация в control» достаточно Dex. Замена на
Keycloak не влияет на код: используется стандартный OIDC discovery, меняется
только `OIDC_ISSUER`/client credentials (ADR фиксирует это как допустимую замену).

**Следствия:** production требует HTTPS и реального IdP; конфигурация Dex в
репозитории — только dev (`config.yaml.tmpl` + генерируемый
`config.generated.yaml`, оба без production-секретов).
