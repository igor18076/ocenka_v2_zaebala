# apps/web — frontend платформы Ocenka

Статическое приложение без сборки: `index.html` подключает React 18,
ReactDOM, Babel и Lucide из `/ui_kits/ocenka-app-v2/vendor/`, JSX
транспилируется в браузере (`<script type="text/babel" data-presets="react">`).
Всё бизнес-состояние — только серверное, через внешний API core `/api/v1`
(cookie-сессия, тот же origin). Сборщиков, npm-зависимостей и CDN нет.

## Что здесь лежит

```
apps/web/
├── index.html                 точка входа: стили, vendor-скрипты, порядок загрузки
├── css/
│   ├── tokens.css             копия tokens/*.css (цвета, типографика, отступы, elevation)
│   ├── ds.css                 копия components/ui.css (кнопки, поля, карточки, таблицы…)
│   ├── layout.css             копия layout-утилит корневого styles.css
│   └── app.css                стили приложения: shell, workflow, баннеры, login, модалки, findings
├── js/
│   ├── util.js                форматирование (ru-RU), словари статусов, валидаторы, безопасные ссылки/имена
│   ├── api.js                 fetch-обёртка: Problem Details, retry только для GET, abort/timeout,
│   │                          Idempotency-Key, загрузка с прогрессом, скачивание, опрос заданий
│   ├── state.js               сессия (/me), контекст организации, уведомления (polling 20 с),
│   │                          тосты, guard несохранённых изменений, права/роли
│   ├── components/
│   │   ├── primitives.jsx     Icon, Button, Card, Badge, поля, Table, Tabs, Modal, ConfirmDialog, Toasts…
│   │   ├── forms.jsx          useAsync (загрузка с abort), useForm (валидация + field_errors + dirty),
│   │   │                      useConfirm, ConflictPanel, useDebounced, useTitle
│   │   ├── jobs.jsx           опрос задания 202 → GET /jobs/{id} каждые 1,5 с, отмена/повтор
│   │   └── layout.jsx         Sidebar (сворачивание — единственная localStorage-настройка),
│   │                          Topbar (поиск, переключатель организации, уведомления, профиль),
│   │                          AppShell, workflow-степпер, вкладки и шапка проекта
│   ├── screens/
│   │   ├── LoginScreen.jsx        вход через OIDC, 401/ошибка bootstrap
│   │   ├── ProjectsScreen.jsx     список (cursor-пагинация), поиск, фильтр статуса, создание
│   │   ├── ProjectScreen.jsx      загрузка проекта, шапка, вкладки, 404/403
│   │   ├── ProjectOverview.jsx    карточка проекта, объект оценки, задание на оценку
│   │   ├── ProjectDocuments.jsx   загрузка (multipart+прогресс), список, скачивание, извлечение
│   │   ├── ProjectEvidence.jsx    факты, фильтр, источник с подсветкой, ручное добавление, конфликты
│   │   ├── ProjectComparables.jsx поиск аналогов (202), кандидаты со score, утверждение/снимок
│   │   ├── ProjectCalculation.jsx расчёт (202), шаги, подходы, утверждение, история версий
│   │   ├── ProjectDraft.jsx       генерация черновика, редактор разделов, ссылки на факты, причина правки
│   │   ├── ProjectValidation.jsx  протокол findings, блокировка финализации, журнал решений
│   │   ├── ProjectReports.jsx     финализация → DOCX/PDF/XLSX, скачивание, версии отчётов
│   │   ├── ProjectJobs.jsx        журнал фоновых заданий проекта с живым статусом
│   │   ├── AdminScreen.jsx        сотрудники/роли, лицензии, подписка, потребление, организации
│   │   └── AuditScreen.jsx        журнал аудита + уведомления
│   ├── app.jsx                hash-роутер, guard перехода, границы ошибок, boot
│   └── tools/
│       ├── check-syntax.cjs   транспиляция всех JSX вендорным Babel + компиляция JS (node vm)
│       ├── check-wiring.cjs   загрузка всех скриптов в заглушке браузера, проверка P./U./L./Forms.
│       ├── check-render.cjs   рендер экранов в stub-DOM с mock-fetch (не браузер!)
│       └── mock-api.cjs       локальный статический сервер + синтетический /api/v1 для UI-проверок
└── README.md
```

`tools/*` — только dev-утилиты. Приложение их не импортирует; данные в
`mock-api.cjs` синтетические и никогда не попадают в интерфейс production.

## Почему стили скопированы

Caddy отдаёт `apps/web` как `/srv/web` и монтирует отдельно только
`/ui_kits`, `/assets` и корневой `/styles.css` (см. `compose.yaml`, сервис
`web`). Корневой `styles.css` состоит из `@import tokens/*.css` и
`components/ui.css`, а эти каталоги в контейнер не смонтированы — импорты
вернули бы 404, и приложение осталось бы без дизайн-системы. Поэтому
`css/tokens.css`, `css/ds.css`, `css/layout.css` — точные копии исходников
(имена классов и токенов совпадают), а `css/app.css` содержит только
композицию приложения. При изменении дизайн-системы копии нужно обновить.

## Маршруты (hash-роутер)

| URL | Экран |
|---|---|
| `#/` или `#/projects` | список проектов (query `q`, фильтр статуса) |
| `#/projects/<uuid>` | карточка проекта → «Обзор» |
| `#/projects/<uuid>/documents` | документы |
| `#/projects/<uuid>/evidence` | факты |
| `#/projects/<uuid>/comparables` | аналоги |
| `#/projects/<uuid>/calculation` | расчёт |
| `#/projects/<uuid>/draft` | черновик отчёта |
| `#/projects/<uuid>/validation` | проверка и финализация |
| `#/projects/<uuid>/reports` | версии отчёта и файлы |
| `#/projects/<uuid>/jobs` | фоновые задания проекта |
| `#/admin` | администрирование (org_admin / platform_admin) |
| `#/audit` | аудит и уведомления |

Hash выбран, чтобы deep-link работал и в Caddy (`try_files {path} /index.html`),
и при открытии `index.html` напрямую; серверные пути не нужны.

## Какие API-вызовы используются

Все запросы идут в `/api/v1` c `credentials: same-origin`.

| Экран | Методы |
|---|---|
| Вход | `GET /auth/login` (редирект), `POST /auth/logout` |
| Сессия | `GET /me`, `POST /me/active-organization`, `GET /organizations` |
| Проекты | `GET /projects?limit&cursor&q&status`, `POST /projects`, `GET /projects/{id}`, `PATCH /projects/{id}` |
| Объект / задание | `GET|POST /projects/{id}/assets`, `GET|PUT /projects/{id}/assignment`, `GET /organizations/{id}/members` |
| Документы | `GET|POST /projects/{id}/documents`, `GET /projects/{id}/documents/{docId}`, `GET …/content`, `POST …/extract` |
| Факты | `GET|POST /projects/{id}/evidence`, `PATCH /projects/{id}/evidence/{evidenceId}` |
| Аналоги | `POST /projects/{id}/comparables/search`, `GET|POST /projects/{id}/comparables`, `PATCH …/comparables/{id}` |
| Расчёт | `GET|POST /projects/{id}/calculations`, `POST …/calculations/{id}/approve`, `GET /knowledge/methods` |
| Черновик | `GET|POST /projects/{id}/drafts`, `PATCH /projects/{id}/drafts/{draftId}` |
| Проверка | `GET|POST /projects/{id}/validations`, `GET /projects/{id}/reviews`, `POST /projects/{id}/reviews/finalize` |
| Отчёты | `GET|POST /projects/{id}/reports`, `GET …/reports/{reportId}/artifacts/{format}` |
| Задания | `GET /jobs?project_id`, `GET /jobs/{id}`, `POST /jobs/{id}/cancel`, `POST /jobs/{id}/retry` |
| Админ | `GET|POST /organizations`, `GET|POST /organizations/{id}/members`, `GET|POST /organizations/{id}/licenses`, `DELETE …/licenses/{licenseId}`, `GET|PATCH …/subscription`, `GET …/usage` |
| Аудит | `GET /audit`, `GET /notifications` |

Асинхронные операции (202) всегда сопровождаются опросом `GET /jobs/{id}`
с интервалом 1,5 с; опрос прекращается по `succeeded`/`failed`/`cancelled`,
по ошибке или при уходе с экрана (AbortController). Список отчётов
дополнительно обновляется каждые 2 с, пока есть `queued`/`rendering`.

## Состояние и безопасность

- Бизнес-данные — только на сервере; после перезагрузки и в другом браузере
  всё читается из API.
- `localStorage` — единственный ключ `ocenka.ui.prefs.v1` (свёрнутость
  сайдбара). Токенов, документов, фактов и проектов там нет.
- Пользовательские данные рендерятся как текст (React escaping);
  `dangerouslySetInnerHTML`, `innerHTML`, `document.write`, `alert()` не
  используются. Внешние ссылки проходят проверку схемы (`http/https`) и
  открываются с `rel="noopener noreferrer"`.
- Form-submit с сервера (`field_errors`) раскладывается по полям, ошибка
  показывается баннером с `message` + `trace_id`; 409/412 показывают
  «Конфликт версий» и кнопку «Перечитать данные» без потери правок.
- Кнопки операций скрываются по `permissions` из `/me` (при отсутствии
  списка используется консервативный fallback по ролям), сервер всё равно
  проверяет права; 403 показывается понятным сообщением.
- Доступность: skip-link, `main` с `tabIndex=-1`, фокус-видимые состояния,
  `aria-current` в навигации, `aria-invalid`/`aria-describedby` на полях,
  `role="alert"` у ошибок, `aria-modal` и Escape/фокус-ловушка в модалках,
  `aria-live` у тостов и статусов загрузки, подписи `th scope="col"` и
  `caption` у таблиц.

## Как проверить

### 1. Синтаксис и связность (без браузера)

```powershell
node apps/web/tools/check-syntax.cjs
node apps/web/tools/check-wiring.cjs
node apps/web/tools/check-render.cjs
```

- `check-syntax` транспилирует все `.jsx` вендорным Babel (тем же, что в
  браузере) и компилирует результат + все `.js` в `node:vm`.
- `check-wiring` исполняет все скрипты в заглушке браузера и проверяет, что
  каждое обращение `P.`, `U.`, `L.`, `Forms.`, `Jobs.`, `AppStore.`, `API.`
  указывает на существующий экспорт.
- `check-render` рендерит через настоящий ReactDOM (в stub-DOM) вход,
  список проектов (включая пустое состояние и 404 проекта), все вкладки
  проекта с данными по контракту, админку, аудит и проверяет клики
  (создание проекта, извлечение, утверждение факта, поиск аналогов,
  блокировку финализации, переход по вкладкам). Это **не** браузерный тест:
  он не проверяет вёрстку, CSS и реальные сетевые ответы.

### 2. В браузере без Docker (mock API)

```powershell
node apps/web/tools/mock-api.cjs 18080
# открыть http://127.0.0.1:18080/
```

Сервер отдаёт `apps/web` по путям, аналогичным Caddy (`/ui_kits`, `/assets`),
и синтетический `/api/v1` с уже «вошедшим» пользователем. Так можно пройти
все экраны, состояния загрузки/пустоты/ошибки и проверить вёрстку.
Ограничение: это заглушка, а не проверка реального core.

### 3. В браузере с реальным стеком

```powershell
.\scripts\tasks.ps1 up      # или: docker compose up --build -d
# открыть http://localhost:8080/ → редирект на Dex
```

Нужны поднятые core, Dex и применённые миграции. Вход выполняется на
стороне core: `GET /api/v1/auth/login` → Dex → callback → cookie
`ocenka_session`. Проверять по чек-листу `tests/e2e/ui_smoke.md`.

## Что смотреть на каждом экране (ручная проверка)

| Экран | Состояния/действия для проверки |
|---|---|
| Вход | анонимный вход, ошибка bootstrap (404/сеть), сообщение об истёкшей сессии, редирект на Dex |
| Проекты | skeleton загрузки, список, пустое состояние, «ничего не найдено», пагинация, создание, 409 |
| Обзор | шаги workflow, правка карточки, dirty-guard, конфликт ревизий, объект, задание, ошибки полей |
| Документы | пусто, загрузка + прогресс + отмена, `pending→available`, отказ 413/415, скачивание, извлечение |
| Факты | фильтр по статусу, источник с фрагментом, ручное добавление, утверждение/отклонение, конфликты |
| Аналоги | пусто, поиск (202+job), score/объяснение, ручное добавление, утверждение, неизменный снимок |
| Расчёт | пусто, запуск (202+job), шаги, подходы, предупреждения, утверждение, история версий |
| Черновик | пусто, генерация (LLM off), редактор разделов, ссылки на факты, причина правки, dirty-guard |
| Проверка | пусто, запуск, протокол error/warning/info, блокировка финализации, подтверждение предупреждений |
| Отчёты | генерация форматов, очередь/рендер, скачивание DOCX/PDF/XLSX, версии, «старый не перезаписан» |
| Задания | список, живой прогресс, отмена, повтор, ошибка задачи |
| Админ | сотрудники/роли, приглашение, лицензии (назначить/отозвать), подписка, потребление, организации |
| Аудит | журнал, фильтр по проекту, уведомления (polling), непрочитанные, нет права `audit.read` |

> Dev-утилиты в `apps/web/tools/` попадают в статическую раздачу, потому что
> Caddy монтирует `apps/web` целиком. Приложение их не загружает. Если нужно
> исключить их из production-раздачи, перенесите каталог в `tests/` или
> закройте путь `/tools/*` в Caddy — на работу UI это не влияет.

## Что не проверено (на момент передачи)

- Реальный рендер в браузере и вёрстка: браузер в среде разработки не
  запускается (Chromium падает на `platform_channel` — sandbox запрещает
  named pipes). CSS не валидировался инструментами, только вручную.
- Интеграция с живым core: OIDC-редирект, cookie, CSRF, реальные 202/задания,
  multipart-загрузка, скачивание файлов, права `permissions` — проверяются
  только на заглушках/по контракту.
- Точные коды `code` Problem Details от core (UI маппит известные коды и
  статусы, неизвестные показывает как «Не удалось выполнить запрос» + trace_id).

## Известные ограничения контракта (и как UI их обходит)

1. **Нет обновления объекта оценки.** В контракте только `GET|POST
   /projects/{id}/assets`; `PATCH` отсутствует. UI позволяет добавить объект и
   показывает существующие, но не редактирует их; на экране есть пояснение.
2. **У факта нет поля `revision`.** Для `PATCH /evidence/{id}` требуется
   `expected_revision`; UI передаёт ревизию проекта и показывает её в модалке.
3. **Нет истории версий черновика.** `GET /drafts` возвращает версии
   черновика; редактор сохраняет с `expected_revision` из `draft.revision`,
   но отдельного эндпоинта истории правок нет — список версий показывает
   только сами черновики.
4. **Нет отметки уведомления прочитанным.** UI показывает непрочитанные
   (`read_at == null`) и обновляет список polling'ом, но не вызывает
   несуществующий метод.
5. **Имена прав не зафиксированы полностью.** Явно известны
   `evidence.approve`, `comparable.approve`, `calculation.approve`,
   `audit.read`. Для остальных используется fallback по ролям; сервер
   остаётся источником истины, 403 обрабатывается.
6. **`expected_revision` для задания/объекта.** `AssignmentUpsert` и
   `AssetCreate` принимают его как ревизию проекта — UI передаёт
   `project.revision`.
7. **Смена организации.** После `POST /me/active-organization` приложение
   перезагружает контекст (перемонтирует экраны) и уводит на список проектов;
   открытые несохранённые формы при этом теряются по определению смены tenant.
8. **CSRF.** Контракт не описывает CSRF-токен для cookie-сессии; UI полагается
   на SameSite-cookie и same-origin. Если core введёт CSRF-заголовок, его
   нужно добавить в `api.js` централизованно.
9. **Шрифты.** Дизайн-система подключает Golos Text / IBM Plex Mono с Google
   Fonts (`tokens/fonts.css`), но CSP Caddy (`font-src 'self'`) и отсутствие
   сети в контуре это блокируют. В `css/tokens.css` внешний `@import` убран,
   используются системные fallback-шрифты из стека токенов. Если в контейнер
   положат локальные `.woff2`, достаточно добавить `@font-face` в `css/app.css`.
10. **Синтетические данные в `tools/`.** `mock-api.cjs` и `check-render.cjs`
   содержат тестовые фикстуры по контракту. Они не подключаются к
   `index.html` и не используются приложением; production UI при пустом
   ответе API показывает пустые состояния, а не эти данные.
11. **Проверка стилей.** CSS-копии не проходили через линтер/браузер: в среде
   подготовки не запускается Chromium (sandbox запрещает named pipes). Баланс
   скобок и отсутствие дублей проверены скриптом, визуальная проверка — за
   ревьюером по `tests/e2e/ui_smoke.md`.
