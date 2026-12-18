# Аудит frontend: процесс оценки Ocenka (для нового ТЗ)

**Когда:** 18.12.2026, 23:19–23:40 (Asia/Irkutsk)
**Стенд:** `http://192.168.0.28:8080`; вход `appraiser@ocenka.local` (роль `appraiser`, организация «Оценка-Столица»); проект `1a0f793e-9c44-4eff-8581-a6f9149511c8` (`PRJ-58E68093`, заголовок «ТЕСТ_НЕ ДЛЯ КЛИЕНТОВ — земельный участок, Иркутск, 300 м², 18.12.2026»), статус `COMPARABLE_REVIEW`, `revision=13`.
**Режим:** только чтение. Подтверждения/отклонения/расчёты не запускались, данные не менялись. `POST /projects/{id}/readiness` — read-only preview, вызывался для диагностики. UI-реакция на 409/422 проверялась перехватом ответа Playwright (`page.route`) без реального POST `/calculations`.
**Артефакты:** `shots/` (скриншоты), `text/` (innerText экранов/модалок), `api/` (JSON-дампы GET + readiness), скрипты `pw-*.mjs` в этой же папке. Скрипты ходят на стенд с теми же учётными данными; повторный запуск read-only (кроме `pw-postdeploy`/`pw-errors`, где POST-ы перехвачены и не доходят до сервера).
**Важно о времени:** во время аудита стенд обновили. В первом замере (до выкатки) `POST /readiness` → 404, `GET /knowledge/methods` без `requirements`; в 23:32 `readiness` → 200, `requirements` появились (коммит `3933bf5` от 23:28 «feat(valuation-workflow): readiness, method requirements, finish selection, bulk ops (P0)»). Скриншоты вкладок сняты в 23:23, до этой выкатки, но frontend-файлы на стенде совпадают с локальными (sha256 после нормализации EOL), поэтому выводы по UI актуальны; readiness-факты — после выкатки. Где существенно — время указано.
**Состояние данных на конец аудита (23:33):** 50 аналогов (5 `approved`, 45 `proposed`), 1 факт (`approved`), 1 объект (`land`), 0 документов, 0 расчётов, 0 проверок, 0 отчётов, 0 черновиков; чек-лист 37% (3 из 8); 1 задание `comparables.search` (succeeded, 100%, 20:33).

---

## 0. Резюме (TL;DR)

1. **9 вкладок есть, но это другой набор.** Сейчас: Обзор, Документы, Факты, Аналоги, Расчёт, Черновик отчёта, Проверка, Отчёты, Задания (`components/layout.jsx:513-523`). Целевых «Объект оценки», «Поиск аналогов», «Выбранные аналоги», «Сравнение», «Методики», «История» нет; «Отчёт» раздроблен на три вкладки, «Факты» и «Задания» в целевой набор не входят. Плюс над вкладками висит 10-шаговый степпер, дублирующий навигацию и обрезающий подписи.
2. **Аналоги — одна тяжёлая таблица.** 50 строк, каждая 258 px на десктопе (таблица 12 874 px, прокрутка контента 13 656 px), без фильтров, сортировки, пагинации, чекбоксов, массовых операций и «Завершить подбор». Утверждение по одному: 2 клика + обоснование ≥5 символов; для 45 `proposed` по старой семантике это минимум 90 кликов и 45 обоснований. По новому `readiness` 45 `proposed` уже не блокируют (нужен ≥1 `approved`), но UI об этом не знает и показывает старый текст.
3. **«Оценка близости» выводит сырой JSON.** В колонке 210 px печатаются `Components: {"contribution":0.25,"detail":"|Δ|=0.00 m²",...}` и `Weights: {"area":0.25,...}` (50/50 кандидатов имеют такую структуру). Это главная причина высоты строк. На мобильном таблица 16 048 px в высоту и 874 px шириной в контейнере 322 px.
4. **Расчёт: в модалке только методика + версия + read-only ревизия.** Нет параметров `cost.*`, `income.*`, `weights.*/applied.*`, корректировок, весов. POST отправляет `{method_code, method_version, expected_revision}` без `overrides` (`ProjectCalculation.jsx:435`), хотя новый контракт ждёт `overrides` (`services/core/internal/store/artifacts.go:18-25`). Дефолт — `combined` (первый в каталоге), а `readiness` для него `ready:false` (нужны веса/applied); `comparative` при этом `ready:true`. UI не вызывает readiness, поэтому показывает старую подсказку «…рассмотрите всех оставшихся кандидатов» и после клика получает 422 с длинным текстом, который нечем исправить.
5. **409-фикс работает.** Реальные/смоделированные ответы: `409 invalid_project_status` и `409 calculation_not_ready` → обычный `ProblemBanner` с русским `detail` и `trace_id`, без «Конфликта версий»; `409 revision_conflict` → `ConflictPanel` с ревизией сервера (r14); `422` → ошибка под полем (если поле есть) + «Проверьте заполнение полей формы.» + `trace_id`. «undefined» на 9 вкладках не встречено; `pageerror` не было.
6. **Но есть отдельный контрактный баг финализации:** при `validation.status === 'warnings'` backend требует `acknowledged_findings` (коды предупреждений), а UI шлёт только `{expected_revision, comment}` (`ProjectValidation.jsx:73-76`), хотя чекбокс «Ознакомлен…» есть только в локальном state. Итог: финализация с предупреждениями всегда 422; пользователь не может подтвердить коды. Плюс любой 409/412 в финализации трактуется как «Конфликт версий» (`:163`), хотя сервер шлёт workflow-коды (`draft_required`, `validation_required`, …).
7. **Устаревание расчёта не отображается.** Backend теперь отдаёт `is_stale` и `project_revision` (`models.go:180-181`, `artifacts.go:447-448`), frontend их не читает. `ProjectCalculation` смотрит только `status==='superseded'`, но для `superseded` всё равно показывает кнопку «Утвердить расчёт» (`:271`); в карточке результата «Ревизия проекта» = `project.revision` (r13), хотя заголовок — «Результат расчёта r12» (`:293`). «Стоимость объекта» на Обзоре берёт последний `approved` без проверки ревизии (`ProjectOverview.jsx:131-133`) — старый утверждённый расчёт может выглядеть текущим. Проверено на подменённом ответе GET `/calculations` (реальных расчётов у проекта нет).
8. **Главный рычаг — уже готовый backend.** После выкатки (23:32) на стенде фактически проверены: `POST /projects/{id}/readiness` (условия + `next_actions` + счётчики) и `requirements` в `/knowledge/methods`. Маршруты `POST /comparables/bulk`, `POST /comparables/finish`, `PUT /projects/{id}/method`, `PATCH /projects/{id}/assets/{asset_id}` есть в router/HEAD; их вызовы в этом аудите не выполнялись. Поля `is_stale`/`project_revision` есть в коде; на живом ответе с расчётом не проверены (расчётов 0). Frontend **не вызывает ни один из этих контрактов** (проверено grep). Это позволяет делать P0 под готовые API, а не писать новый backend.
9. **Дефекты экранов:** бейдж `proposed` (сырой enum) в «Готовность к отчёту» (`ProjectOverview.jsx:91`); `description` вместо `text` у EmptyState «Стоимость объекта» → подсказка не выводится (`:160-163`); «Стадия: comparables» сырым кодом (`:325`); обрезанные названия шагов степпера; `retry` в `Jobs.JobProgress` не перезапускает опрос (`onRetryStarted` никто не передаёт, `jobs.jsx:155`); ошибки `/checklist` и `/calculations` на Обзоре молча скрывают карточки (`return null`); в консоли 403 на `/organizations/{org}/members` (не блокирует).
10. **Масштаб P0:** ≈1,2–1,8 тыс. строк (readiness/шапка, параметры расчёта, массовые операции + finish, stale, фиксы). Полные 9 вкладок + карточка/сравнение/методики/история — ещё ≈1,6–2,4 тыс. строк (P1). Карточка с фото/историей/дублями уже проектируется в backend (`services/market/internal/objectcard/`, untracked; core-маршруты `objects` появились в рабочем дереве, но на стенде 404); без выкатки фото/историю не показать.

---

## 1. Карта вкладок/экранов и соответствие целевым 9 вкладкам

### 1.1 Как есть сейчас

| value (route) | Подпись | Компонент | Файл | Что на экране (наблюдение) |
|---|---|---|---|---|
| `overview` | Обзор | `ProjectOverview` | `screens/ProjectOverview.jsx` | «Готовность к отчёту» (чек-лист 3/8, 37%), «Стоимость объекта» (пусто), «Карточка проекта», «Задание на оценку», «Объект оценки» (1 участок, готовность 57%) |
| `documents` | Документы | `ProjectDocuments` | `screens/ProjectDocuments.jsx` | загрузка (multipart), таблица документов (0), «Извлечь» |
| `evidence` | Факты | `ProjectEvidence` | `screens/ProjectEvidence.jsx` | фильтры Все/Предложены/Утверждены/Отклонены/Конфликты, таблица (1 факт), «Конфликты фактов» |
| `comparables` | Аналоги | `ProjectComparables` | `screens/ProjectComparables.jsx` | «Подбор аналогов» (45/5/50), «Ручное добавление», таблица 50 строк, модалки поиска/утверждения/отклонения/ручного добавления |
| `calculation` | Расчёт | `ProjectCalculation` | `screens/ProjectCalculation.jsx` | «Расчёт» (0), «Контроль версий», пустое состояние, «Выполнить расчёт» |
| `draft` | Черновик отчёта | `ProjectDraft` | `screens/ProjectDraft.jsx` | генерация черновика, редактор разделов, версии |
| `validation` | Проверка | `ProjectValidation` | `screens/ProjectValidation.jsx` | запуск проверки, протокол, «Финализация ревизии» (заблокирована), журнал решений |
| `reports` | Отчёты | `ProjectReports` | `screens/ProjectReports.jsx` | форматы DOCX/PDF/XLSX, история версий, предпросмотр |
| `jobs` | Задания | `ProjectJobs` | `screens/ProjectJobs.jsx` | таблица фоновых заданий, «Показать ещё» |

- Роутер: `screens/ProjectScreen.jsx:17-27` (`TAB_SCREENS`), `:32-33` (неизвестный tab → `overview`), `js/app.jsx:100-104` (маршрут `projects/:id/:tab`).
- Подписи/порядок: `components/layout.jsx:513-523`; `ProjectTabs` (`:525-535`) поддерживает `count`, но `ProjectScreen` не передаёт `counts` (`ProjectScreen.jsx:126`) → счётчики на вкладках не выводятся.
- Над вкладками — 10-шаговый `WorkflowSteps` (`layout.jsx:487-511`) с `STAGE_TAB` (`:473-485`). Это вторая навигация: шаги и вкладки не совпадают 1:1 (напр. `CALCULATING` и `CALCULATION_REVIEW` → `calculation`; `REPORT_REVIEW` → `reports`). Подписи обрезаются CSS (`app.css:634-639`), 10-й шаг переносится один на вторую строку (см. `shots/tab-overview.png`).
- Заголовок проекта: `ProjectHeader` (`layout.jsx:537-577`) — статус-пилюля, код, ревизия, ответственный (короткий id), даты. **Нет** выбранной методики, готовности к расчёту, счётчиков аналогов/фактов.

### 1.2 Соответствие целевым 9 вкладкам

| # | Целевая вкладка | Сейчас | Что переиспользовать | Что нужно |
|---|---|---|---|---|
| 1 | **Обзор** | `overview` | `ReadinessCard`, `ValuationSummaryCard`, `ProjectCard`, `AssignmentCard` (`ProjectOverview.jsx:20-60`) | Очистить от разросшегося «Объекта оценки»; компактный readiness + прогресс; исправить бейджи/пустоту; счётчики |
| 2 | **Объект оценки** (характеристики+документы+фото) | отдельной нет; `AssetsCard` внутри Обзора + вкладки `documents`, `evidence` | `AssetCard`/`CreateAssetModal` (`ProjectOverview.jsx:548-838`), `ProjectDocuments`, `ProjectEvidence` | Новый `ProjectObject.jsx`: подвкладки «Характеристики / Документы / Факты / Фото»; `PATCH /assets/{id}` (есть, не используется); фото — из object-card API (см. §5) |
| 3 | **Поиск аналогов** (авто+ручной, карточки/таблица/карта) | модалка `SearchComparablesModal` + общая таблица в `comparables` | `SearchComparablesModal` (`ProjectComparables.jsx:326-404`), `Jobs.JobProgress`, `AddComparableModal` | Новый `ProjectSearch.jsx`: панель фильтров, режимы «Карточки/Таблица/Карта», сортировка, пагинация, сохранение фильтров; кандидаты отдельно от выбранных |
| 4 | **Выбранные аналоги** (утверждение, массовые, «Завершить подбор») | вся таблица `comparables` | `SnapshotDetails`, `ComparableDecisionModal`, `Table`, `Tabs` | Чекбоксы + массовые действия + «Завершить подбор» + фильтры статусов; новые статусы `selected/not_used/excluded` |
| 5 | **Сравнение** (объект vs аналоги, отклонения, корректировки) | **нет** | `SnapshotDetails`, компоненты `score_explanation`, `StepRow`/`ApproachCard` как образец | Новый `ProjectComparison.jsx`: таблица «объект vs утверждённые», Δплощади/цены/м², корректировки, веса. **Корректировок нет в DTO** — нужны поля/эндпоинт |
| 6 | **Методики** (выбор и применимость) | только `select` в модалке расчёта | `/knowledge/methods` (уже с `requirements`), `methodActiveVersion`, форма параметров | Новый `ProjectMethods.jsx`: карточки методик, применимость/ограничения/входы, выбор + `PUT /projects/{id}/method`, статус готовности |
| 7 | **Расчёты** | `calculation` | весь `ProjectCalculation` | Readiness, параметры/`overrides`, `is_stale`, блокировка approve устаревшего, исправление ревизии |
| 8 | **Отчёт** | 3 вкладки: `draft`, `validation`, `reports` | `ProjectDraft`, `ProjectValidation`, `ProjectReports` | Обёртка `ProjectReport.jsx` с подвкладками «Черновик / Проверка / Файлы»; алиасы старых маршрутов; ack предупреждений |
| 9 | **История** | разрознено: журнал решений в `validation`, `ProjectJobs`, история расчётов, история отчётов | `ProjectJobs`, таблица `reviews` (`ProjectValidation.jsx:313-335`), history-таблицы | `ProjectHistory.jsx`: решения/ревизии/задания/отчёты. **Эндпоинта истории ревизий в router нет**; `GET /audit` требует `audit.read`, у appraiser его нет (`api/me`: permissions без `audit.read`) |

### 1.3 Что дублируется / отсутствует

**Дублируется**
- Два меню: 10-шаговый `WorkflowSteps` и 9 вкладок `ProjectTabs`. На мобильном степпер занимает почти весь первый экран (см. `shots/mobile-comparables.png`).
- «Готовность к отчёту» (чек-лист, 37%) vs серверный `readiness` (для comparative — `ready:true`). Два разных смысла «готовности», оба видны пользователю (первый — на Обзоре, второй — только в API).
- «Объект оценки»: карточка в Обзоре + отдельные вкладки «Документы» и «Факты» — три места про один объект.
- «Аналоги»: поиск, кандидаты, утверждённые и отклонённые — в одном списке; целевые «Поиск аналогов» и «Выбранные аналоги» разделены.
- «Отчёт»: `draft` + `validation` + `reports` — три вкладки вместо одной.
- История расчётов, история отчётов, журнал решений, задания — четыре разных «истории».
- «Стоимость объекта» на Обзоре дублирует результат расчёта.

**Отсутствует**
- Целевые вкладки 2–6 и 9; единая шапка прогресса; readiness к расчёту и кнопки перехода; параметры методик; массовые операции и finish; сравнение; карточка объявления; `is_stale`; фильтры/сортировка/пагинация аналогов; сохранение фильтров; «переоткрытие подбора».

### 1.4 Куда встроить (предложение по маршрутам)

- Оставить `TAB_SCREENS` (`ProjectScreen.jsx:17-27`) и добавить ключи: `object`, `search`, `comparison`, `methods`, `history`, `report` (значение `comparables` — «Выбранные аналоги»).
- **Старые маршруты не удалять, а сделать алиасами** (важно для тестов, см. §7.5): `documents` → `object` + подвкладка «Документы»; `evidence` → `object` + «Факты»; `draft|validation|reports` → `report` + подвкладка; `jobs` → `history`; `overview` и `calculation` без изменения.
- `PROJECT_TABS` заменить на целевой порядок; `counts` передавать из `ProjectScreen` (например, `comparables: approved/total`, `evidence`, `calculation`). `Tabs` уже умеет `count` (`primitives.jsx:587-610`).
- `STAGE_TAB` (`layout.jsx:473-485`) пересобрать под новые ключи: `COMPARABLE_REVIEW` → `search`/`comparables`, `DRAFTING`/`VALIDATING`/`REPORT_REVIEW` → `report`, `FINALIZING`/`FINALIZED` → `report`, `ARCHIVED` → `overview`; либо заменить степпер компактной шапкой (см. §7, P0-1) — тогда `WorkflowSteps` можно оставить только на Обзоре.
- Строку `PROJECT_STATUS` уже можно использовать для человекочитаемой стадии вместо сырого `project.stage` (`util.js:10-22`).

---

## 2. Текущий поток аналогов

### 2.1 Как проходит сейчас (наблюдение на проекте, rev 13)

1. Вкладка «Аналоги» → `GET /projects/{id}/comparables` → 50 записей: 45 `proposed`, 5 `approved`.
2. «Запустить поиск» → модалка «Поиск аналогов по рынку»: **только 3 поля** — `Дата оценки (as_of)`, `Радиус, м` (0…100000), `Максимум кандидатов` (1…200, по умолчанию 50) (`ProjectComparables.jsx:372-402`). Кнопка «Запустить поиск» → `POST /comparables/search` (body `as_of`, `radius_m`, `limit`; `filters` не отправляется) → 202 + `job_id` → `Jobs.JobProgress` (опрос 1,5 с) → по успеху toast + reload списка.
3. Строка кандидата: «Утвердить» → модалка «Утвердить аналог» (снимок + поле «Обоснование выбора», обязательное, ≥5 символов; `:418-423`) → `PATCH /comparables/{id}` `{status:'approved', expected_revision, selection_reason}` → toast, reload, reload проекта. «Отклонить» → модалка «Отклонить аналог» (причина необязательна) → `PATCH` `status:'rejected'`.
4. Утверждённая строка: статус «Утверждён», «Утверждён: дата», обоснование, бейдж «Снимок зафиксирован» (`:167-169`); действий нет — ни «Отменить утверждение», ни «Исключить», ни «К сравнению».
5. «Добавить аналог вручную» → модалка 9 полей (`:502-512`): адрес, источник, цена, валюта (RUB), площадь, дата наблюдения (`datetime-local`), ссылка, ID рыночного наблюдения, обоснование. Валидация: «заполните хотя бы одно из адрес/цена/ссылка» (`:522-524`); цена/площадь не обязательны; комнатность/этаж/год/стены/состояние/фото/описание добавить нельзя. `POST /comparables` → `proposed`.
6. **Сейчас в данных:** 5 утверждённых уже есть. `readiness` для `comparative` — `ready:true`; 45 `proposed` не блокируют (warning: «Нерассмотренных кандидатов: 45… кнопка „Завершить подбор“ переведёт их в „не использован“»). Но кнопки «Завершить подбор» в UI нет; статичная подсказка в модалке расчёта по-прежнему требует «рассмотрите всех оставшихся кандидатов» (см. §3.2).

### 2.2 Сколько кликов и где блокирует

| Действие | Клики/ввод сейчас | Комментарий |
|---|---|---|
| Открыть поиск | 1 клик | Кнопка «Запустить поиск» в шапке карточки |
| Запустить поиск (значения по умолчанию) | +1 клик, ожидание job | 2 клика всего; поля можно не трогать |
| Утвердить одного кандидата | 2 клика + текст ≥5 символов | «Утвердить» → «Утвердить аналог»; иначе ошибка «Обоснование выбора обязательно (не короче 5 символов)» |
| Отклонить одного | 2 клика | причина необязательна |
| Добавить вручную | 2 клика + ввод | минимум одно из адрес/цена/ссылка |
| Утвердить/отклонить 45 кандидатов по одной | **90 кликов + 45 обоснований** (если все approve) | массовых операций нет; по старому правилу это было условием разблокировки расчёта |
| «Завершить подбор» | **нет кнопки** | `POST /comparables/finish` есть в router/HEAD (`router.go:233`), UI не вызывает; фактический вызов не проверялся |
| Массовые действия | **нет** | `POST /comparables/bulk` есть в router/HEAD (`router.go:232`), UI не вызывает; `bulkActions`: approve/reject/select/unapprove/exclude/restore/not_used (`valuation_selection.go:38-41`) |
| Переоткрыть подбор | **нет** | нет ни UI, ни эндпоинта (в store есть только `selection_closed_at`; сброса/реопена нет) |

**Где блокируется расчёт сегодня.** До выкатки живой сервер отвечал на POST расчёта `409 invalid_project_status`: «Расчёт пока недоступен (статус COMPARABLE_REVIEW): утвердите хотя бы один аналог и рассмотрите всех оставшихся кандидатов…» (реальный факт из `.cache/e2e/calc-fix-verify5.log` и `.cache/e2e/calc-409b.log`, 22:54/22:48). После выкатки (23:32) `POST /readiness` для проекта: `comparative` → `ready:true` (5 approved ≥1; facts pending 0; asset area 300; status allowed); `combined`/`cost`/`income` → `ready:false` из-за незаполненных параметров методики. То есть правильный ответ сервера — **расчёт по comparative уже возможен**, а по cost/income/combined упирается в отсутствие полей ввода в UI. При этом модалка по-прежнему предвыбирает `combined` (первый элемент каталога) и пишет «Расчёт пока недоступен».

### 2.3 Статусы, фильтры, действия

- В данных: `approved` (5), `proposed` (45). UI-маппинг `U.REVIEW_STATUS` — `proposed/approved/rejected/conflict` (`util.js:51-56`), используется для аналогов через `StatusPill kind='evidence'` (`ProjectComparables.jsx:155`). Новые статусы backend (`selected`, `not_used`, `excluded`; `valuation_selection.go:213-243`) в маппинге отсутствуют → покажутся сырым английским и не попадут в счётчики «Кандидатов/Утверждено» (`:110-111`, `:220-226`).
- **Фильтров по статусу в аналогах нет** (в отличие от «Фактов», где есть 5 вкладок-фильтров `ProjectEvidence.jsx:16-22,187-192`). Нет поиска по таблице, сортировки, пагинации, чекбоксов; `counts` для `Tabs` не передаются.
- Действия в строках (`:166-196`): `proposed` → «Утвердить», «Отклонить»; `approved` → только бейдж; `rejected` → «Утвердить» активна, «Отклонить» disabled (повторно утвердить можно). Нет «Вернуть в кандидаты» / «Исключить» / «Не использовать» / «Отменить утверждение» / «К сравнению» / «Открыть карточку».
- Единственная «карточка» — inline-блок `SnapshotDetails` (`:41-92`) в ячейке и в модалках; ссылка «Открыть источник» (`target=_blank`, `rel=noopener noreferrer`) и свёрнутый `details` «Все поля снимка (8)».

### 2.4 Что показывает UI по кандидату (фактически)

- Основное (`SNAPSHOT_PRIMARY`, `:18-24`): адрес, комнатность, этаж, площадь, цена, валюта, цена/м², год постройки, стены, состояние, источник, ссылка, дата наблюдения. **В этом проекте** присутствуют только адрес, площадь, цена, валюта, цена/м², источник, ссылка, дата; комнатности/этажа/года/стен/состояния в snapshot нет (участок).
- «Все поля снимка (8)»: `deal_type`, `explanation` (сырой JSON), `listing_id`, `observation_id`, `price_kind`, `quality_flags`, `quality_score`, `score`. `explanation` дублирует `score_explanation` (50/50 совпадений).
- Блок «Оценка близости» (`:127-146`): `U.fmtScore(score)` + первые 6 записей `objectEntries(score_explanation)` в виде чипов. При фактической структуре (`algorithm_version, area_mode, components, geo_mode, score, weights`) это: «Algorithm version: baseline-v2», «Area mode: exact», **«Components: [{"contribution":0.25,"detail":"|Δ|=0.00 m², subject=300.00 m²",...}]»**, «Geo mode: unavailable», «Score: 0.9907», **«Weights: {"area":0.25,"distance":0.35,"recency":0.2,"rooms":0.12,"type":0.2}»**. При этом реально считались только 3 компонента (area, type, recency; `geo_mode=unavailable`, комнат нет), сумма активных весов 0.65 — показ полного `weights` вводит в заблуждение.
- Ни фото, ни описания, ни координат, ни истории цен в snapshot нет (см. §5).

### 2.5 Чего нет (сводно)

Карточка объявления; фото/галерея; описание; полные характеристики по категории (в т.ч. комнаты/этаж для квартир — только если придут в snapshot); история цен/версий; дубли; карта (координат нет); сравнение; массовые операции; «Завершить подбор»; переоткрытие; фильтры/сортировка/пагинация; сохранение фильтров; отмена утверждения/исключение.

---

## 3. Расчёт

### 3.1 Экран и модалка

- Экран `ProjectCalculation`: «Расчёт» (всего 0, утверждено 0, текущая ревизия r13), «Контроль версий» (текст + «Расчётов ещё нет.»), пустое состояние «Расчётов пока нет» + кнопка, `RunCalculationModal`, `ApproveCalculationModal` (`ProjectCalculation.jsx:106-402`).
- Кнопка «Выполнить расчёт» **активна всегда** (гейтинга по готовности нет).
- **Поля `RunCalculationModal`** (`:423-544`), факт из DOM (`text/modal-run-calculation*.txt`): только 3 контрола:

| Поле | id | Тип | Значение по умолчанию | Примечание |
|---|---|---|---|---|
| Методика | `calc-method` | select | `methods[0]` = `combined.real_estate.v1` | 4 опции: combined, comparative, cost, income; в подписи `(code, v1)`; **requirements не показываются** |
| Версия методики | `calc-method-version` | text, inputMode numeric | `active_version` выбранной (1) | подсказка «Активная версия: v1. Доступны: v1.»; сервер поддерживает только v1 |
| Ожидаемая ревизия проекта | `calc-expected-revision` | text, readOnly | `project.revision` (13) | подсказка про 409 |

- Кнопки: «Отмена», «Запустить расчёт». **Нет**: `cost.n`, `cost.m`, `cost.k_per`, `cost.k_reg`, `cost.k_zon`, `cost.k_seis`, `cost.k_f`, `cost.zd`, `cost.k_ind`, `cost.vat_pct`, `cost.rate_code`; `income.area_m2`, `income.rent_per_m2_month`, `income.vacancy_pct`, `income.opex_pct`, `income.cap_rate_pct`; `weights.comp/income/cost`, `applied.comp/income/cost`; весов и корректировок аналогов (`adj_torg_pct`, `adj_loc_pct`, `adj_rep_pct`, `adj_flr_pct`); пояснений применимости/ограничений; сохранения выбранной методики.
- POST-body сейчас: `{ method_code, method_version, expected_revision }` (`:435`). Новый контракт: `CalculationRequest` содержит `Overrides map[string]any` с json-тегом `overrides,omitempty` (`services/core/internal/store/artifacts.go:18-25`); без `overrides` cost/income/combined не пройдут readiness/валидацию.
- Каталог `/knowledge/methods`: сейчас 4 методики, у каждой `requirements` (появились после выкатки): `requires_comparables`, `min_comparables`, `required_inputs`, `optional_inputs`, `required_object_fields`, `applicability`, `limitations`, `comparable_rule`… (`valuation_methods.go:40-58`). UI берёт только `code/name/versions/active_version`; при ошибке каталога молча подставляет `{items: []}` (`ProjectCalculation.jsx:121`) и показывает ручной ввод кода методики (нормальный fallback, но без предупреждения).
- Выбор методики нигде не сохраняется: `PUT /projects/{id}/method` (принимает `method_code, method_version, parameters, expected_revision`; `valuation_methods.go:368-373`) не вызывается. `project.selected_method_code` в GET проекта сейчас отсутствует (не выбран); поля в `Project` есть (`models.go:28-31`).

### 3.2 Readiness: сервер уже умеет, UI — нет

`POST /api/v1/projects/{id}/readiness` (тело `{method_code?, method_version?, parameters?}`, read-only) отдаёт `ready`, `summary`, `conditions[]` (key/label/ok/blocking/detail/action/action_tab/action_label), `missing_characteristics`, `data_errors`, `warnings`, `next_actions`, `counts`, `validation_performed` (`valuation_readiness.go:76-96`). Фактические ответы 23:32 (`api/readiness.json`, `readiness-summary.txt`):

| Методика | ready | summary / чего не хватает | next_actions |
|---|---|---|---|
| `comparative.real_estate.v1` | **true** | «Проект готов к расчёту…»; 5 approved ≥1; 45 proposed не блокируют; warning про 45 proposed и отсутствие координат | — |
| `combined.real_estate.v1` | **false** | `weights: веса подходов обязательны для согласования`; missing 6: веса 3 подходов + applied 3; next: «Заполнить параметры расчёта» → tab `calculation` | 1 |
| `cost.real_estate.ncs.v1` | **false** | missing 2: «Базовый показатель НЦС, ₽/м²», «Мощность объекта для НЦС, м²» | 1 |
| `income.real_estate.v1` | **false** | missing 5: площадь PGI, арендная ставка, недозагрузка, opex, cap_rate | 1 |

- Ни один экран не вызывает `/readiness` (grep: только слово «Готовность» у чек-листа). `RunCalculationModal` показывает **статичный** баннер по `project.status` (`ProjectCalculation.jsx:461-467`): для COMPARABLE_REVIEW — «…утвердите хотя бы один аналог и рассмотрите всех оставшихся кандидатов…». Это **противоречит** фактическому readiness (comparative ready; proposed не блокируют) и вводит в заблуждение.
- Кнопка «Запустить расчёт» не блокируется при `!ready`; после клика пользователь получает 409/422 (см. §3.5) — без `next_actions` и без перехода к нужному разделу.
- На Обзоре «Готовность к отчёту» = `/checklist` (3/8, 37%, `ready_for_finalize:false`) — это другой домен (готовность к финализации), не готовность к расчёту. Вводит в заблуждение рядом с «Расчёт пока недоступен».
- **Дефолт модалки — `combined`** (первый в каталоге, `ProjectCalculation.jsx:427,447`), а сервер по умолчанию (если `method_code` пуст) выбирает `comparative` (`resolveMethod`, `valuation_methods.go:347-365`). Пользователь, открывший модалку и нажавший «Запустить расчёт» без смены методики, получает 422 про веса, которых негде ввести. Это P0-дефект.

### 3.3 Что показывает результат / история / утверждение

- Результат (`:262-347`): заголовок «Результат расчёта rN», `StatusPill` статуса, кнопка «Утвердить расчёт» (если `canApprove && status !== 'approved'` — **в т.ч. для `superseded`**), итоговая стоимость, `DetailList`: методика, версия, «Ревизия проекта» (**`project.revision`**, не ревизия расчёта — `:293`), «Утверждён»; warnings списком; «Шаги расчёта» (formula/inputs/result/unit; доп. поля в details) или EmptyState; «Подходы и согласование» (стоимость, вес, комментарий; 3 колонки).
- История (`:143-202`, `:359-371`): «История расчётов» — ревизия, методика (код + версия), результат, статус (`computed/approved/superseded`), создан, «Открыть». Выбранный по умолчанию — `calculations[0]` (самый новый), даже если он `superseded`.
- «Контроль версий» (`:233-244`): текст про «Устарел» + бейдж `Выбран: rN · <статус>`; при 0 расчётов — «Расчётов ещё нет.».
- Утверждение (`ApproveCalculationModal`, `:550-628`): показывает ревизию расчёта, методику, результат, короткий `input_hash`; поле «Комментарий к решению» (необязательно); POST `/projects/{id}/calculations/{calc}/approve` `{expected_revision, comment}`; 409 `revision_conflict` → ConflictPanel; иные ошибки → ProblemBanner.
- **Нет:** `is_stale`/`project_revision` (backend отдаёт), предупреждения «расчёт устарел, требуется пересчёт», кнопки «Пересчитать» рядом с устаревшим, запрета утверждать устаревший (сервер сам вернёт 409 `stale_calculation`, `artifacts.go:488-492`, но UI кнопку показывает).

### 3.4 Устаревание расчёта — факты

- Backend: `Calculation.IsStale bool` (json `is_stale`), `ProjectRevision int` (json `project_revision`) (`models.go:180-181`), заполняются в `ListCalculations`: `c.IsStale = c.Revision != project.Revision` (`artifacts.go:447-448`). При `bumpRevision` старые `pending/computed` становятся `superseded`, а `approved` — нет (`projects.go:368-375`) → старый approved остаётся `approved`, но `is_stale=true`.
- Frontend: grep `is_stale|project_revision` → 0 совпадений. `ProjectCalculation` статус `superseded` показывает «Устарел», но:
  - кнопка «Утвердить расчёт» остаётся (`:271`);
  - в `DetailList` «Ревизия проекта» = r13 при заголовке «Результат расчёта r12» (`:293`);
  - нет баннера «устарел» и ссылки на пересчёт;
  - на Обзоре `ValuationSummaryCard` берёт `approved[0]` без фильтра `is_stale`/ревизии (`ProjectOverview.jsx:131-133`) → старый approved может показываться как «Последний утверждённый расчёт текущей ревизии».
- **Проверка:** реальных расчётов у проекта 0, поэтому UI проверен на подменённом `GET /calculations` (`page.route`, два item: r12 `superseded` и r10 `approved`, `is_stale:true`; `shots/calc-mock-superseded-top.png`, `calc-mock-superseded.png`). Видно: «Результат расчёта r12», бейдж «Устарел», активная «Утвердить расчёт», в деталях «Ревизия проекта r13». Это не реальные данные — только проверка отображения; ответы помечены `trace: audit-*`.

### 3.5 409/422: что фактически показывает UI

Все проверки — через `page.route` с телами, повторяющими реальные ответы (реальный POST `/calculations` не отправлялся, чтобы не создавать расчёт; состояние проекта осталось rev 13, 0 расчётов). Скриншоты и тексты — в `shots/modal-run-*.png`, `text/modal-run-*.txt`.

| Сценарий | Код/статус | Что показал UI | Оценка |
|---|---|---|---|
| Реальный pre-deploy 409 (лог 22:54, `.cache/e2e/calc-fix-verify5.log`) | 409 `invalid_project_status`, detail «Расчёт пока недоступен (статус COMPARABLE_REVIEW): утвердите хотя бы один аналог…» | В модалке 2 баннера: info «Расчёт пока недоступен…» + красный баннер с **русским detail** и `trace_id`; «Конфликта версий» нет | **Фикс 409 работает** |
| Мок: 409 `invalid_project_status` (то же тело) | 409 | То же: detail + `trace_id: audit-409-demo`; `has conflict block:false`; без «undefined» | OK (`modal-run-409-invalid-status.png`) |
| Мок: 409 `revision_conflict` (detail «…ревизия 14, ожидалась 13», field_error «Актуальная ревизия: 14…») | 409 | Жёлтый `ConflictPanel`: «Конфликт версий: данные уже изменились», «Серверная версия объекта новее (r14)», кнопки «Перечитать данные» / «Закрыть» | OK (`modal-run-409-revision-conflict.png`) |
| Мок: 422 `validation_failed` (+field_error `method_version`, версия 99) | 422 | «Проверьте заполнение полей формы.», «Полей с ошибками: 1», `trace_id`; под полем «Версия методики» — «Версия 99 не найдена в каталоге методик.»; **server detail не показан** (код из `CODE_MESSAGES` перекрывает) | Поле — OK; detail теряется (`modal-run-422.png`) |
| Мок: **новый** 422 `calculation_invalid_input` (detail собран из реального readiness combined; 2 field_errors с `field:"readiness"`) | 422 | «Проверьте заполнение полей формы. Расчёт недоступен: weights: веса подходов обязательны… Не заполнены параметры методики: …» + «Полей с ошибками: 2» + trace. **Ошибки не привязаны к полям — их нет в DOM; только счётчик** | Текст виден, но действовать негде (`modal-run-422-invalid-input.png`) |
| Мок: **новый** 409 `calculation_not_ready` (detail из readiness) | 409 | Красный баннер с detail + trace; `has conflict block:false` | OK (`modal-run-409-not-ready.png`) |
| Мок: 422 `comparables/search` (field_error `as_of`) | 422 | Баннер «Проверьте заполнение полей формы. / Полей с ошибками: 1 / trace_id» + под датой «Дата оценки не может быть в будущем.»; detail сервера не показан | Поле — OK (`modal-search-422.png`) |

Дополнительно по коду: `api.js:504-531` (`humanMessage`) и `:549-555` (`errorText`) — исправление для 409/412 с русским `detail`; `forms.jsx:166-167` — `conflict` только для `revision_conflict|conflict` (или field_error с этим кодом). Для новых кодов `calculation_invalid_input`/`calculation_not_ready` сообщения не входят в `CODE_MESSAGES` → будет показан русский detail (подтверждено моком). «undefined»/`NaN`/`[object Object]` в innerText 9 вкладок не найдено; `pageerror` — 0.

---

## 4. Ошибки/сообщения/UX-баги

### 4.1 Таблица дефектов

| ID | P | Где | Факт | Как чинить |
|---|---|---|---|---|
| F-01 | **P0** | `screens/ProjectValidation.jsx:59,73-76,139-145`; `services/core/internal/store/review_flow.go:429-453`; `contracts/openapi/core.v1.yaml:2738-2741` | При `validation.status==='warnings'` backend требует `acknowledged_findings` (коды предупреждений), иначе `422 warnings_require_decision`. UI шлёт только `expected_revision`+`comment`; чекбокс «Ознакомлен…» — локальный state, никуда не уходит. | При `acknowledged` отправлять `acknowledged_findings: warnings.map(f=>f.code)`, `decision:'approved'`; показывать чекбоксы по каждому warning; добавить отказ (`decision:'rejected'`). |
| F-02 | **P0** | `screens/ProjectCalculation.jsx:427,447,461-467`; `readiness.json` | Модалка предвыбирает `combined` (`methods[0]`) → по readiness `ready:false` (нужны веса/applied); `comparative` — `ready:true`. Статичная подсказка требует «рассмотреть всех оставшихся» (устарело: 45 proposed не блокируют). | Вызывать `/readiness` при открытии; показывать `conditions`/`summary`/`next_actions`; предвыбирать сохранённую/готовую методику (или `comparative`), не `methods[0]`; убрать/обновить статичный текст; блокировать запуск при `!ready`. |
| F-03 | **P0** | `ProjectCalculation.jsx:423-544`, `:435`; `artifacts.go:18-25`; `handlers_pipeline.go:178-199` | Нет полей параметров метода; POST без `overrides`. `readiness` для cost/income/combined: false (missing 2/5/6). После деплоя это тупик: 422 с длинным detail, вводить нечего. | Форма параметров по методике (см. §7 P0-2), отправлять `overrides`, маппить field_errors на поля. |
| F-04 | **P0** | `ProjectCalculation.jsx:271,293`; `ProjectOverview.jsx:131-133`; `models.go:180-181`; `artifacts.go:447-448` | `is_stale`/`project_revision` не читаются; «Ревизия проекта» в карточке = r13 при заголовке r12; «Утвердить расчёт» доступна для `superseded`; «Стоимость объекта» не фильтрует stale approved. | Использовать `is_stale`/`project_revision`; баннер «Устарел — выполните новый расчёт»; скрывать approve для stale/superseded; в детали — `selected.revision`; в Обзоре — только не устаревшие или помечать. |
| F-05 | P1 | `ProjectOverview.jsx:160-163`; `primitives.jsx:220-229` | `EmptyState` получает `description`, а рендерит `props.text` → подсказка «Выполните расчёт…» не выводится (на скриншоте только заголовок). | Заменить на `text:`; или поддержать `description` в `EmptyState`. |
| F-06 | P1 | `ProjectOverview.jsx:91`; `primitives.jsx:171-190` | `StatusPill` без `kind` → бейдж «proposed» (сырой enum) в «Готовность к отчёту»; тон нейтральный. | `kind:'evidence'` + собственные подписи (`В работе`/`Готов`) либо `Badge` с текстом. |
| F-07 | P1 | `ProjectOverview.jsx:325`; `:319-330` | «Стадия: comparables» — сырой `stage`; рядом статус «Подбор аналогов». | `U.PROJECT_STATUS[project.status]` или маппинг стадий; скрыть дубль. |
| F-08 | P1 | `ProjectComparables.jsx:130-144`; `api/comparables.json` | «Оценка близости» печатает raw JSON `components`/`weights`; 50/50 кандидатов; 3 компонента с `detail`; веса включают неактивные `distance`/`rooms` (geo unavailable). | Рендерить `components[]` как строку «area: 0.9375 · Δ=20 м² · вклад 0.2344»; веса — только активные/в tooltip; `algorithm_version`/`geo_mode` — в «подробнее». |
| F-09 | P1 | `components/jobs.jsx:145-162`; `:155` | Кнопка «Повторить» у failed job вызывает `POST /jobs/{id}/retry`, но `onRetryStarted` никто не передаёт (grep: только определение) → опрос не перезапускается, UI остаётся «Ошибка» (по коду; UI-прогон не делал). | В `JobProgress` после retry подхватывать новый `job_id` из ответа (`next.id`/`next.job_id`) и перезапускать watcher; прокинуть `onRetryStarted` из всех 5 экранов. |
| F-10 | P1 | `ProjectValidation.jsx:160-170`; `review_flow.go:399-427` | Любой 409/412 финализации показывается как `ConflictPanel` («Конфликт версий…»), хотя сервер шлёт `invalid_project_status`, `calculation_not_approved`, `draft_required`, `validation_required`, `validation_failed`. Пользователь получает ложное «Перечитайте данные». (По коду; UI-прогон не делал.) | Применять ту же классификацию, что `forms.jsx:166-167` (conflict только для `revision_conflict`), иначе ProblemBanner с detail. |
| F-11 | P1 | `ProjectValidation.jsx:54-62` | `blockReasons` перечисляет только проверочные причины; при `Проверок 0` пишет лишь «Проверка ещё не выполнялась…» и не сообщает, что нет аналогов/расчёта/черновика; кнопок перехода нет. | Строить блок-лист из `/readiness` + `/checklist`; добавлять action-кнопки на вкладки. |
| F-12 | P1 | `ProjectComparables.jsx:110-111,220-226`; `util.js:51-56` | Новые статусы `selected/not_used/excluded` не маппятся и не считаются; после включения finish/bulk счётчики «Кандидатов/Утверждено/Всего» будут врать, статусы — сырыми. | Расширить `REVIEW_STATUS/TONE`; считать по всем статусам; фильтры по статусам. |
| F-13 | P2 | `ProjectOverview.jsx:81-82,130` | Ошибка `/checklist` → `ReadinessCard` возвращает `null`; нет данных/ошибка `/calculations` → `ValuationSummaryCard` возвращает `null` → карточки молча исчезают. | Показывать `ProblemBanner`/`Skeleton`/retry; не скрывать ошибку. |
| F-14 | P2 | `ProjectOverview.jsx:24-35`; наблюдение сети | На Обзоре `GET /organizations/{org}/members` → 403 (у appraiser нет `org.manage`); catch возвращает `[]`, но в консоли `Failed to load resource: 403`. Select ответственного показывает только «Текущий ответственный (7f1b0d2c…)». | Не вызывать members без права (`AppStore.can('organization.manage')`), не логировать как ошибку; либо дать отдельный справочник. |
| F-15 | P2 | `ProjectOverview.jsx:576-580` | Текст «Контракт внешнего API не содержит операции изменения существующего объекта (только создание)» — **неверно**: `PATCH /projects/{id}/assets/{asset_id}` есть в router (`router.go:184`, HEAD и worktree). PATCH не проверялся (read-only). | Добавить редактирование (`AssetFormModal` + PATCH) и убрать текст. |
| F-16 | P2 | `ProjectCalculation.jsx:485-501` | После 409 workflow (`invalid_project_status`/`calculation_not_ready`) проект не перечитывается и `expected_revision` остаётся старым; `onProjectChange` вызывается только в ConflictPanel. | После любого 409 перечитывать проект/readiness; обновлять expected_revision. |
| F-17 | P2 | `ProjectCalculation.jsx:121` | Ошибка каталога методик проглатывается → ручной ввод кода без предупреждения (fallback есть). | Показывать баннер «каталог недоступен», валидировать код. |
| F-18 | P2 | `ProjectScreen.jsx:32-33` | Неизвестный tab (включая опечатку/старый URL) молча показывает Обзор, URL не меняется. | Явный 404/redirect на валидный tab. |
| F-19 | P2 | `ProjectScreen.jsx:46-52`, `app.jsx:169-190` | Ревизия перечитывается только в `openTab`; при Back/Forward (hashchange) reload не вызывается → возможен устаревший `expected_revision`. Не проверял браузером. | Перечитывать проект на любой смене tab (в `useEffect` по `route.raw`), либо по `visibilitychange`/Focus. |
| F-20 | P2 | `ProjectComparables.jsx:502-525` | Ручной аналог можно создать без цены/площади (только «адрес или цена или ссылка»); потом `comparables_quality`/`comparable_data_invalid` заблокирует расчёт. | В форме требовать price>0, area>0 (или предупреждать) + те же поля, что snapshot; серверная валидация уже есть. |
| F-21 | P2 | `ProjectValidation.jsx:54-62,181` | `disabled` кнопки финализации скрывает причину подсказкой только в блок-листе; при 6+ причинах список не структурирован; нет ссылок. | См. F-11. |
| F-22 | P2 | `ProjectCalculation.jsx:299` | `String(warning)` — если сервер вернёт объект warning, будет `[object Object]`. В реальных данных не проверено (расчётов нет). | `U.valueSummary(warning)` / поддержать объект. |

### 4.2 Пустые/частичные данные (наблюдения)

- Пустые состояния на месте и читаемы: Документы («Документов пока нет»), Расчёт («Расчётов пока нет»), Проверка («Проверка ещё не выполнялась» + блок финализации), Отчёты («Отчётов пока нет»), Черновик («Черновиков пока нет»), Задания («Заданий пока нет»).
- При 45 `proposed` расчёт не заблокирован в UI (кнопка активна), но `readiness` уже `ready:true` для comparative — UI не использует.
- Обзор при ошибке `/checklist`/`/calculations` — карточки исчезают (F-13); при 403 members — fallback, без сообщения.
- Проект с 404/403/невалидным UUID обрабатывается корректно (`ProjectScreen.jsx:54-105`): баннеры/EmptyState.
- Проверено сканом `document.body.innerText` на 9 вкладках: `undefined|NaN|[object Object]` — **не найдено** (`pw-ui-run.log`). `pageerror` — 0; console error — только 403 members (F-14).

---

## 5. Объектная карточка

### 5.1 Карточка аналога: что уже приходит в `ProjectComparables`

Фактические ключи `snapshot` (50/50 записей, `api/comparables.json`):

| Ключ | Есть | Где в UI | Комментарий |
|---|---|---|---|
| `address`, `area_m2`, `price`, `currency`, `price_per_m2`, `source`, `source_url`, `observed_at` | да | основной блок `SnapshotDetails` | ссылка «Открыть источник» |
| `deal_type`, `price_kind`, `listing_id`, `observation_id`, `quality_flags`, `quality_score`, `score` | да | только `details` «Все поля снимка (8)» | `listing_id` уникален (50/50), как и `observation_id` |
| `explanation` | да | `details` (сырой JSON) | 50/50 равен `score_explanation`; дублировать не нужно |
| `rooms`, `floor`, `floors_total`, `year_built`, `wall_material`, `condition` | **нет (0/50)** | были бы в основном блоке (`SNAPSHOT_PRIMARY`) | для участка не применимы; для квартир приходят (тест UX-audit проверяет `PROJECT_ROOMS`) |
| `photos/images`, `title`, `description`, `lat`, `lon`, `adjustments`, история цен | **нет** | — | ключевая нехватка для карточки/карты/сравнения |

- `score_explanation`: 50/50 — `{algorithm_version, area_mode, components[3], geo_mode:'unavailable', score, weights}`; `components`: `{contribution, detail, name, value, weight}` (area, type, recency); `weights` одинаковые и включают неактивные `distance:0.35`, `rooms:0.12`.
- **Готовая (но ещё не подключённая) карточка объекта в backend:** в рабочем дереве (untracked) появился пакет `services/market/internal/objectcard/` (`types.go`, `build.go`, `parse.go`, `duplicates.go`) и `services/market/internal/api/object_card.go`: `GET /internal/v1/objects/{id}` (`?observation_id=`), `POST /internal/v1/objects/batch` (`market/internal/api/api.go:126-127`). `Card` содержит `object` (в т.ч. `photos []string`, `description`, `attributes[]`, `lat/lon`, `floor`, `rooms`, `year_built`, …), `history`, `price_history`, `changes`, `actuality`, `duplicates`, `meta` (`types.go:177-237`). К 23:35 в рабочем дереве появились и core-маршруты: `GET /projects/{id}/objects/{object_id}`, `POST /projects/{id}/objects/batch`, `POST /projects/{id}/comparables/from-object` (`services/core/internal/api/router.go:235-237`, `handlers_objects.go`, uncommitted). **На стенде они пока 404 route_not_found** (проверено 23:36 по `observation_id` и `listing_id` первого кандидата, `api/object-probe.json`), т.е. UI вызвать карточку не может до выкатки. В snapshot уже есть `listing_id`/`observation_id` для ссылки на карточку.
- Политика фото: только URL из источника (`PhotoPolicy` в `types.go`); сервис не скачивает/не проксирует. Значит галерее нужны fallback/placeholder, `referrerpolicy="no-referrer"`, лимит и защита от hotlink.

### 5.2 Карточка объекта оценки (subject asset)

- Сейчас: `AssetCard` (`ProjectOverview.jsx:605-676`): вид (`land`), адрес, регион, город, кадастровый №, площадь 300, этажность 0 (для участка выглядит странно), год/стены/состояние — «—»; «Готовность объекта: 57%», «Не заполнено: год постройки, материал стен, состояние»; координаты — пусто; доп. атрибуты не показаны (в ответе `assets` поля `attributes` нет).
- Фото, описания, истории, ссылки на источник, ответственного, даты создания — нет. Редактирование отсутствует (F-15).
- **Куда:** новая вкладка «Объект оценки»: шапка-карточка (фото/галерея слева, характеристики по категории + «Готовность объекта» справа), ниже подвкладки «Документы» (`ProjectDocuments`) и «Факты» (`ProjectEvidence`), «История изменений» (из object-card/аудита). Для subject-фото: в API `Asset` нет `photos`; можно: (а) добавить `photos`/`attributes` в asset-контракт, (б) хранить как документы с `kind=photo` и показывать превью через `GET /documents/{id}/content` (blob → objectURL), но у documents нет превью-поля; нужен backend/контракт.

### 5.3 Где разместить карточку и действия

**Для аналога (P1):**
- Новый маршрут `#/projects/:id/comparables/:comparableId` (или drawer по `?card=<id>`) с сохранением фильтров/позиции в URL (`status`, `q`, `sort`, `page`, `card`). Возврат — по Back/кнопке «К списку» с восстановлением scroll (сейчас его можно хранить в `sessionStorage`; при модалках прокрутка не сбрасывается — проверено).
- Содержимое: галерея (из `objectcard.Object.Photos`), цена + цена/м², заголовок/описание, характеристики (`Attributes`, `AdditionalParams`), история (`History`, `PriceHistory`, `Changes`), актуальность, дубли (`Duplicates`), источник (кнопка «Открыть источник»), бейдж «Снимок аналога» (snapshot vs текущие данные источника).
- Действия (липкая панель): **Утвердить**, **Отклонить**, **К сравнению**, **Исключить**, **Открыть источник**; для утверждённых — «Отменить утверждение»/«Исключить»/«К сравнению»; для `rejected/excluded/not_used` — «Вернуть в кандидаты». Доступность по `AppStore.can('comparable.approve')` и `status`. Для найденного в поиске объекта (ещё не аналог проекта) — «Добавить в аналоги» через `POST /projects/{id}/comparables/from-object` (маршрут есть в рабочем дереве `router.go:235`, на стенде 404 — не выкачен).
- «К сравнению»: добавить id в URL/state сравнения и перейти на `comparison` (или отметить чекбоксом и потом «Сравнить выбранные»). Backend не нужен, если сравнивать по snapshot; корректировки — отдельный вопрос.

**Для subject-объекта (P1):** вкладка «Объект оценки» — карточка + документы + факты + фото.

---

## 6. Поиск и режимы

### 6.1 Что есть сейчас

| Аспект | Сейчас |
|---|---|
| Форма поиска | модалка: `as_of` (дата, по умолчанию `project.valuation_date`), `radius_m` (0…100000), `limit` (1…200, 50) (`ProjectComparables.jsx:326-404`) |
| Тело запроса | `{as_of?, radius_m?, limit?}`; `filters` не отправляется |
| Ручной расширенный поиск | **нет**; только «Добавить аналог вручную» (одна запись, 9 полей) |
| Фильтры в UI | **нет** (ни по типу, ни по цене, ни по площади, ни по источнику/дате) |
| Таблица | одна, без сортировки/пагинации; 50 строк (limit 200) |
| Карточки | **нет** (только строки таблицы) |
| Карта | **нет**; в snapshot нет `lat/lon`, у объекта координат нет; `geo_mode:"unavailable"`; readiness предупреждает «географическое сходство… недоступно» |
| Сортировка | **нет** (порядок сервера = rank 1…50; заголовки — просто `th`) |
| Пагинация | **нет**; единственный «Показать ещё» — в `ProjectJobs` (`ProjectJobs.jsx:166-169`) |
| Сохранение фильтров | **нет** для аналогов; в проектах есть `?q=&status=` (URL), но не здесь; localStorage не используется |

### 6.2 Что можно добавить без переписывания backend

- `handleSearchComparables` уже принимает `filters` (`handlers_pipeline.go:35-63`); core пробрасывает в market **allowlist**: `price_min`, `price_max`, `area_min`, `area_max`, `deal_type`, `property_type` (`payloads.go:72-79`). Значит **6 фильтров можно добавить в UI уже сейчас** (без backend-изменений): тип объекта, тип сделки, цена min/max, площадь min/max. `deal_type` по умолчанию `sale` (если не задан; `comparables.go:232-238`).
- Остальные фильтры market (`rooms`, `floor`, `year_built`, `source_code`, `observed_from/to`, `only_active`, `region/city`, … — `market/internal/api/search.go:146-164`) требуют расширения allowlist в core → P1.
- Ручной поиск по объявлениям: `POST /api/v1/market/search` (proxy, `router.go:211`) даёт `observationDTO` с `lat/lon/rooms/floor/source_url/explanation/...` — это кандидат для «ручного расширенного поиска» (P1; нужен UI и, вероятно, добавление observation в проект).
- Карта: `analytics-geo-map.jsx` — уже есть схематичная SVG-карта (H3-ячейки, pan/zoom, без тайлов) и фильтры `analytics-filters.jsx`; их нельзя взять целиком (завязаны на `AnalyticsCore`), но паттерны/стили можно переиспользовать. Для карты аналогов нужны `lat/lon` в snapshot (или запрос object-card по `observation_id`/`listing_id`, где `Object.Lat/Lon` есть) → P1/P2.
- Карточки: новый компонент `ComparableCard` с фото/ценой/метрикой/статусом; переключатель «Таблица / Карточки»; на мобильном — карточки вместо таблицы.
- Сортировка/пагинация: серверный `POST /market/search` умеет `sort`/`cursor`, но `comparables/search` — нет; можно сортировать на клиенте по `rank/score/price/area/observed_at` (50–200 строк) и ввести «Показать ещё по 25» / виртуализацию. Для серверной пагинации нужен backend.
- Сохранение фильтров: URL query (как в проектах) + `sessionStorage` для позиции; состояние переживает reload/назад. Плюс сброс/«Мои фильтры» — P2.
- «Поиск аналогов» как отдельная вкладка: после запуска показывать найденных кандидатов (rank/score), а «Выбранные» — отдельно (approved/selected). Для этого придётся разделить выборки по `status` на клиенте (данные те же) и добавить действия: «Утвердить», «Отклонить», «В список выбранных» (status `selected` через bulk `select`), «К сравнению».

---

## 7. Оценка объёма и инкрементальный план (P0 → P1 → P2)

> Оценка экспертная, не замер. Строки — с учётом JSX/CSS и минимальных тестов; без backend-работ (backend уже дал большинство контрактов).

### 7.1 Файлы: создать / изменить

| Файл | Действие | P | Назначение |
|---|---|---|---|
| `js/components/workflow/ProjectWorkspaceBar.jsx` (new) | создать | P0 | Липкая шапка: этап, прогресс, `N/M` аналогов, выбранная методика, readiness-статус, warnings; action-link на нужную вкладку. Использует `/readiness`, `/checklist`, `/comparables`, `project` |
| `js/components/workflow/ReadinessPanel.jsx` (new) | создать | P0 | Рендер `conditions`, `missing`, `warnings`, `next_actions` (кнопки → `onTabChange`) |
| `js/components/workflow/CalcParamsFields.jsx` (new) | создать | P0 | Поля параметров по методике + валидация + сбор `overrides` (cost/income/combined/comparative adjustments — P1) |
| `js/components/workflow/ComparableBulkBar.jsx` (new) | создать | P0 | Чекбоксы, «Выбрать все», массовые действия, подтверждение, «Завершить подбор» |
| `js/components/workflow/ComparableCard.jsx` (new) | создать | P1 | Карточка аналога: фото/цена/характеристики/статус/действия |
| `js/screens/ProjectObject.jsx` (new) | создать | P1 | Вкладка «Объект оценки»: карточка + документы + факты + фото |
| `js/screens/ProjectSearch.jsx` (new) | создать | P1 | Вкладка «Поиск аналогов»: фильтры, результаты (таблица/карточки/карта), ручной поиск |
| `js/screens/ProjectComparison.jsx` (new) | создать | P1 | Вкладка «Сравнение»: объект vs аналоги, отклонения, корректировки, веса |
| `js/screens/ProjectMethods.jsx` (new) | создать | P1 | Вкладка «Методики»: каталог+requirements, выбор, `PUT /method` |
| `js/screens/ProjectReport.jsx` (new) | создать | P1 | Обёртка «Отчёт»: подвкладки Черновик/Проверка/Файлы |
| `js/screens/ProjectHistory.jsx` (new) | создать | P1 | Вкладка «История»: решения, ревизии, задания, отчёты |
| `js/screens/ProjectComparables.jsx` | изменить | P0 | Разделить кандидатов/выбранных; статусы/фильтры; чекбоксы; bulk/finish; человекочитаемая оценка близости; счётчики |
| `js/screens/ProjectCalculation.jsx` | изменить | P0 | Readiness, params/overrides, default method, is_stale, исправить ревизию, блокировка approve |
| `js/screens/ProjectOverview.jsx` | изменить | P0 | Убрать/свернуть объект, readiness-виджет, исправить бейдж/пустое состояние/stale-сводку |
| `js/components/layout.jsx` | изменить | P0/P1 | Новые `PROJECT_TABS`/`STAGE_TAB`, `counts`; компактная шапка; (P1) алиасы |
| `js/screens/ProjectScreen.jsx` | изменить | P0/P1 | Маршруты/алиасы, `counts`, проброс `onTabChange` в readiness-панель, reload по hashchange |
| `js/screens/ProjectValidation.jsx` | изменить | P0 | `acknowledged_findings`, корректная классификация 409, readiness-блокировка |
| `js/components/jobs.jsx` | изменить | P0 | Retry: перезапуск watcher по новому `job_id` |
| `js/util.js` | изменить | P0 | `REVIEW_STATUS` + `selected/not_used/excluded`, тоны; `CALC` при необходимости |
| `js/components/primitives.jsx` | изменить | P1 (опц.) | `EmptyState` — поддержать `description`; (или только фикс вызова) |
| `js/api.js` | изменить (мало) | P1 | Опционально новые helper-ы (`getReadiness`), новые коды в `CODE_MESSAGES` (`calculation_not_ready`, `calculation_invalid_input`, `stale_calculation`, `warnings_require_decision`) |
| `css/app.css` (или новый `workflow.css`) | изменить | P0/P1 | Шапка, чекбоксы/бар, формы параметров, карточки, сравнение |
| `index.html` | изменить | P0/P1 | Подключить новые JSX-файлы (порядок до `app.jsx`) |
| `apps/web/tools/check-render.cjs`, `browser-check.mjs`, `route-sweep.mjs`, `playwright-ux-audit.mjs` | изменить | P0/P1 | Фикстуры новых эндпоинтов, ожидания новых вкладок, алиасы (см. §7.5) |

Итого: **10–12 новых файлов**, **10–12 изменённых** (включая 4 тестовых), ~**2,5–4,2 тыс. строк** (P0 ~1,2–1,8k; P1 ~1,6–2,4k; P2 ~0,5–1k).

### 7.2 P0 — минимальный путь (не ломая текущие сценарии)

**P0-1. Readiness и постоянная шапка (≈350–450 строк).**
- `ProjectWorkspaceBar` в `ProjectScreen` (под `ProjectHeader` или вместо части степпера): статус, прогресс (`checklist.percent`), «Аналоги: 5 / 50 утверждено», «Выбрана методика: comparative», индикатор «Готов к расчёту / N причин», предупреждения. Источники: `project`, `/checklist`, `/readiness`, `comparables` counts.
- `ReadinessPanel` в `RunCalculationModal` (и/или на вкладке) — `conditions` (ok/blocking/detail), `next_actions` → кнопки `onTabChange(tab)`; при `!ready` кнопка запуска disabled + пояснение; при `ready` — «Запустить расчёт».
- **Graceful fallback:** если `/readiness` 404/ошибка — старая подсказка + не блокировать (на случай отката backend).
- Убрать статичный `statusHint` или заменить на readiness; синхронизировать с новым правилом (45 proposed не блокируют).

**P0-2. Параметры расчёта и `overrides` (≈400–500 строк).**
- В `RunCalculationModal` под выбором методики — поля из `requirements.required_inputs`/`optional_inputs`:
  - `comparative`: веса/корректировки аналогов (`adj_torg_pct`, `adj_loc_pct`, `adj_rep_pct`, `adj_flr_pct`, row weight) — P1, если не успеваем; минимум — показ, что берутся утверждённые аналоги.
  - `cost`: `cost.n`, `cost.m` (обяз.), `cost.k_per`, `cost.k_reg`, `cost.k_zon`, `cost.k_seis`, `cost.k_f`, `cost.zd`, `cost.k_ind`, `cost.vat_pct`, `cost.rate_code`.
  - `income`: `income.area_m2`, `income.rent_per_m2_month`, `income.vacancy_pct`, `income.opex_pct`, `income.cap_rate_pct`.
  - `combined`: `weights.comp/income/cost` (0..100), `applied.comp/income/cost`; при `applied.income` — блок income; при `applied.cost` — блок cost; при `applied.comp` — требование аналогов.
- Валидация: числа, диапазоны, обязательность; имена полей = dot-path (`cost.n`, `income.area_m2`, …), чтобы 422 `field_errors` с `field` попадали в `form.errors[field]`; POST `{method_code, method_version, expected_revision, overrides}`.
- Предвыбор методики: сохранённая (`project.selected_method_code`) или `comparative`, приоритет `ready`; запоминать выбор через `PUT /projects/{id}/method` `{method_code, method_version, parameters, expected_revision}` (P0/P1).
- Дефолт поменять с `methods[0]` на `comparative`/selected; при смене пересчитывать readiness.

**P0-3. Выбранные аналоги: массовые операции + «Завершить подбор» (≈350–450 строк).**
- В `ProjectComparables`: чекбоксы (в `<td>`, `input type=checkbox`), «Выбрать все» для видимого фильтра, счётчик выбранных, тулбар: «Утвердить выбранные», «Отклонить», «Исключить», «Не использовать», «Вернуть в кандидаты», «Снять выбор». Подтверждение массового действия (ConfirmDialog); причина для approve (можно общее поле или модалка).
- Вызов `POST /comparables/bulk` `{action, ids, expected_revision, reason}` → обновить список/проект из ответа (`revision`, `counts`, `items`); обрабатывать 409/422 (ProblemBanner + field_errors).
- «Завершить подбор»: кнопка (видна в `COMPARABLE_REVIEW`/доступных статусах) → ConfirmDialog «45 нерассмотренных будут помечены „не использован“; утверждённые останутся» → `POST /comparables/finish` `{expected_revision}` → баннер/тост с `message` → reload проекта/аналогов; если `ready_for_calculation` — переход на `calculation`. Обрабатывать 409 `insufficient_comparables` (показать `detail` + ссылку к методике/аналогам).
- `REVIEW_STATUS` дополнить: `selected: Выбран`, `not_used: Не использован`, `excluded: Исключён`; счётчики и фильтры по статусам (Все/Предложены/Утверждены/Отклонены/Не использованы/Исключены — по образцу `ProjectEvidence.jsx:16-22,187-192`).
- Действия в строке: для approved — «К сравнению», «Отменить утверждение» (`unapprove`)…; для rejected — «Вернуть» и т.п.

**P0-4. Stale-расчёт (≈80–120 строк).**
- `selected.is_stale`/`selected.project_revision`: баннер «Расчёт устарел: выполнен для r12, текущая r13 — пересчитайте»; кнопка «Пересчитать» (открыть модалку) или «Выполнить расчёт».
- `canApprove && !selected.is_stale && selected.status !== 'approved' && selected.status !== 'superseded'`; для `superseded` скрыть approve; `DetailList` — `selected.revision` (или `project_revision`), а не `project.revision`.
- `ProjectOverview.ValuationSummaryCard`: фильтровать `approved` по `!is_stale` (и `project_revision===project.revision`), иначе показывать «требуется пересчёт»/скрывать; `EmptyState` — с `text`.
- история: колонка «Актуальность»/бейдж «Устарел» для `is_stale`.

**P0-5. Исправления (≈150–250 строк).**
- F-01 (ack findings), F-05 (EmptyState text), F-06/F-07 (бейджи/стадия), F-09 (retry), F-02 (старый текст), F-17/F-18 (по возможности). F-10 — вместе с F-01.

**P0-6. Каркас целевых вкладок (если успевается в P0).** Добавить маршруты `object`, `search`, `comparison`, `methods`, `report`, `history` и `TAB_SCREENS`; старые — алиасы; `PROJECT_TABS` — целевой порядок. До готовности экранов новые вкладки могут рендерить существующие экраны/заглушки. Это даёт «9 вкладок» уже в P0, а наполнение — P1.

### 7.3 P1 — целевые экраны и карточка

- **Объект оценки** (`ProjectObject.jsx`): перенос `AssetsCard`+`CreateAssetModal` (вынести из `ProjectOverview`), `PATCH /assets/{id}`, подвкладки «Документы» (`ProjectDocuments`), «Факты» (`ProjectEvidence`), «Фото»; `readiness.counts`/`method_requirements.required_object_fields`.
- **Поиск аналогов** (`ProjectSearch.jsx`): фильтры `deal_type/property_type/price_min/max/area_min/max` через `filters`; `as_of/radius/limit`; «Найдено N»; вкладки «Таблица / Карточки»; сортировка клиентская; «Показать ещё»; сохранение в URL; ручной расширенный поиск (через `/market/search` или отдельный запрос); карта (после координат).
- **Сравнение** (`ProjectComparison.jsx`): таблица «объект vs утверждённые» (площадь, цена, цена/м², отклонения, источник, дата), корректировки. **Нужно:** где хранить корректировки — в `snapshot`/`Comparable` их нет (в `Comparable` DTO нет `adjustments`, хотя `valuationInput` ищет `m["adjustments"]`, `artifacts.go:947-959`); согласовать с backend (P1-blocker).
- **Методики** (`ProjectMethods.jsx`): карточки 4 методик с `requirements` (applicability/limitations/required_inputs/min_comparables), сохранение выбора `PUT /method`; индикатор готовности по каждой; ссылки на расчёт.
- **Отчёт** (`ProjectReport.jsx`): подвкладки; финализация с ack; предпросмотр; (P2) отклонить ревизию.
- **История** (`ProjectHistory.jsx`): журнал решений (`/reviews`), задания (`/jobs`), история расчётов и отчётов, ревизии (нужен endpoint — в router его нет); для appraiser `GET /audit` недоступен (`audit.read` нет) — не показывать или запрашивать только админам.
- **Карточка аналога** (`ComparableCard.jsx`/route): данные из object-card API через новые core-маршруты `GET /projects/{id}/objects/{object_id}`, `POST /projects/{id}/objects/batch`, `POST /projects/{id}/comparables/from-object` (`router.go:235-237`, в рабочем дереве, на стенде пока 404), фото-галерея (URL-only), история/цены/дубли; действия «Добавить в аналоги/Утвердить/Отклонить/К сравнению/Исключить/Открыть источник»; возврат к списку с сохранением позиции.
- **Переоткрытие подбора:** backend-эндпоинта нет; если требуется — новый `POST /comparables/reopen` (сброс `selection_closed_at`, разрешённые переходы) + кнопка. В P1 не входит без backend.

### 7.4 P2 — улучшения

Карта кандидатов (после lat/lon), график истории цен, «дубли» (данные уже проектируются в objectcard), сохранённые фильтры/наборы, виртуализация >200 строк, серверная сортировка/пагинация, экспорт сравнения, отказ ревизии, массовые решения с причиной из истории, drag&drop порядка, i18n подписей.

### 7.5 Совместимость с существующими тестами (что не сломать)

| Тест | Что завязывается на текущее | Риск при изменениях |
|---|---|---|
| `apps/web/tools/check-render.cjs` | `:542-551` — ожидаемые тексты по **старым** ключам (`overview, documents, evidence, comparables, calculation, draft, validation, reports, jobs`); `:802-812` — клик по «Документы» → `navigate('/documents')`; фикстуры `:333-386` (в т.ч. `score_explanation` — **плоский** объект `{distance, area_delta, price_per_m2}`, у methods нет `requirements/versions`; `/checklist` и `/readiness` **отсутствуют** → сейчас 404) | Если рендерить новые fetch в `ProjectScreen`/`ProjectOverview` без фикстур — 404/скрытые карточки; новые формы должны работать и с плоским `score_explanation`, и без `requirements`; **старые маршруты и тексты** («Кандидаты и утверждённые аналоги», «Оценка близости», «Снимок зафиксирован», «Результат расчёта», «История расчётов», «Черновик отчёта» и т.п.) лучше сохранять или обновлять тест вместе с PR |
| `apps/web/tools/browser-check.mjs` (`npm run ui:check`) | `:460-466` — «Готовность к отчёту», «Заполнено X из Y», «Готовность объекта: N %», «Стоимость объекта» + ₽; `:469-492` — клики по точным подписям вкладок: `Документы, Факты, Аналоги, Расчёт, Черновик отчёта, Проверка, Отчёты, Задания`; `:496-503` — клик по «Отчёты» и «Предпросмотр отчёта» | Переименование подписей вкладок сломает `вкладки проекта открываются`; перенос «Объекта оценки» с Обзора — `Готовность объекта: N %` (если проверяется на Обзоре) надо оставить или обновить тест; `Предпросмотр отчёта` — на вкладке «Отчёт» |
| `apps/web/tools/route-sweep.mjs:134` | обходит старые маршруты `/documents /evidence /comparables /calculation /draft /validation /reports /jobs` и проверяет, что текст >40 символов, без 5xx | Старые маршруты должны остаться рабочими (алиасы) |
| `apps/web/tools/playwright-ux-audit.mjs:255-280` | открывает `projects/PROJECT_ROOMS/comparables`; ждёт в тексте «Комнатность: 2 комн.» и «Этаж: N / M эт.»; мобильный `comparables` | Сохранить `SnapshotDetails` и `SNAPSHOT_PRIMARY`-вывод (или обновить тест при смене разметки). По условию задачи — 63/63; в этом аудите не перезапускалось |
| `playwright-analytics-check.mjs` | не трогает проект — риск только от общих CSS/компонентов | Низкий; избегать глобальных правок `.ock-table`, `.section-tabs` |

Практический порядок: (1) добавить новые фикстуры `/readiness`, `/checklist`, `/comparables/bulk`, `/comparables/finish`, `/method`, `requirements` в `check-render`; (2) держать старые route-ключи как алиасы; (3) тексты-«якоря» тестов сохранять до обновления тестов; (4) обновить `browser-check`/`route-sweep`/`check-render` в том же PR, где меняются подписи; (5) прогнать все четыре набора (в этом аудите не запускались — read-only).

### 7.6 Риски

| Риск | Вероятность/эффект | Митигация |
|---|---|---|
| Backend/фронт рассинхрон (готово, но не задеплоено; контракты ещё меняются: `artifacts.go`, `checklist.go`, `valuation_readiness.go` изменены после коммита) | высокая / высокий | Зафиксировать контракт readiness/bulk/finish в OpenAPI; graceful fallback при 404; contract-тесты; не начинать P0-2 без фактического ответа `/readiness` и полей `overrides` |
| Сломать 63/63 UX и check-render при переименовании вкладок/разметки | средняя / высокий | Алиасы маршрутов, сохранять `SnapshotDetails`/якорные тексты, обновлять тесты одновременно |
| `check-render` фикстуры не покрывают новые эндпоинты | высокая / средний | Добавить фикстуры до включения вызовов; error-фолбэк на 404 |
| Новые статусы (selected/not_used/excluded) без маппинга → сырой английский, неверные счётчики | высокая / средний | F-12 в P0, тест на все статусы |
| Длинные `detail`/`field_errors` ломают вёрстку баннеров (уже видно: 422 — 5 строк текста) | средняя / средний | Ограничить высоту/скролл, `overflow-wrap`, показывать `readiness.summary` + `conditions` вместо простыни detail |
| Нет данных для корректировок/фото/карты — UI придётся делать на моках | высокая / средний | P0 — только то, что есть в API; карточку/сравнение — после core-прокси object-card и полей `adjustments` |
| `finalize` 422 из-за `acknowledged_findings` остаётся, если не чинить | высокая / высокий (блокирует финализацию с предупреждениями) | F-01 первым; тест: validation.status=warnings → POST содержит коды |
| Дефолт `combined` + пустые параметры: пользователь упирается в 422 | высокая / высокий | F-02/F-03; default = comparative/selected; readiness UI |
| 403 members в консоли — UX-аудит «нет ошибок консоли» может упасть | средняя / средний | F-14: не запрашивать members без права |
| `is_stale`/`project_revision` на живом ответе с расчётом не проверены (расчётов 0); поле включено в HEAD `3933bf5` | средняя / средний | Проверить после первого расчёта; fallback `calc.revision !== project.revision` |
| Переоткрытие подбора нечем сделать (нет API) | — / средний | Явно вынести в backend-беклог; не обещать в UI |

---

## 8. Скриншоты и наблюдения

### 8.1 Снимок состояния (на 23:33)

| Показатель | Значение |
|---|---|
| project | `status=COMPARABLE_REVIEW`, `stage=comparables`, `revision=13`, `allowed_next=[CALCULATING, EVIDENCE_REVIEW, ARCHIVED]` |
| comparables | 50: **5 approved**, **45 proposed**; 4 источника (`ads:youla`, `ads:avito`, `ads:cian`, `ads:yandex_realty`); rank 1…50; 5 `selection_reason` |
| evidence | 1 (`approved`, manual) |
| assets | 1: `kind=land`, `address="Улица пушкина"`, `area_m2="300.00"`, `floors=0`, `year_built=null`, `walls=""`, `condition=""`, `lat/lon=null` |
| documents / calculations / validations / reviews / reports / drafts | 0 / 0 / 0 / 0 / 0 / 0 |
| checklist | 37%, 3/8 (assignment, asset, evidence — done; comparables, calculation, draft, validation — нет; report — необязательный) |
| jobs | 1: `comparables.search`, succeeded, 100%, создан 20:33 |
| readiness (23:32) | comparative **ready**; combined/cost/income **not ready** (missing params) |

Состояние менялось вне аудита: в 23:22 заголовок/задание проекта уже были обновлены тестовым сценарием (заголовок «ТЕСТ_НЕ ДЛЯ КЛИЕНТОВ…»); я данные не менял. `git` во время аудита получил коммит `3933bf5` (23:28) и выкатку (23:28–23:32); к 23:35 в рабочем дереве появились core-маршруты object-card (на стенде 404, вызовы не делались).

### 8.2 Скриншоты (в `shots/`)

| Файл | Что доказывает |
|---|---|
| `tab-overview.png`, `overview-tall.png` | 9 вкладок, 10-шаговый степпер с обрезанными подписями, бейдж «proposed» (сырой), «Стоимость объекта» без описания, «Стадия: comparables», объект 57%, «Карточка проекта»/«Задание на оценку» |
| `tab-evidence.png` | фильтры-табы по статусам (образец для аналогов), 1 факт, «Утвердить»/«Отклонить» |
| `tab-comparables.png`, `comparables-tall-1.png`, `comparables-tall-2.png` | таблица 50 строк; «Оценка близости» с raw JSON; счётчики 45/5/50; approve/reject кнопки; «Снимок зафиксирован» у approved; нет чекбоксов/фильтров/пагинации/«Завершить подбор» |
| `modal-search.png` | поиск: только `as_of`, `radius_m`, `limit` |
| `modal-search-422.png` | 422 поиска: field error под датой + баннер + trace |
| `modal-add-comparable.png` | ручное добавление: 9 полей; нет комнат/этажа/года/стен/состояния/фото |
| `modal-approve-comparable.png`, `modal-reject-comparable.png` | снимок кандидата (свёрнутые 8 полей), обязательное обоснование, «Открыть источник» |
| `tab-calculation.png` | «Расчёт» 0, «Контроль версий», пустое состояние, активная «Выполнить расчёт» |
| `modal-run-calculation-postdeploy.png` | модалка: только методика (дефолт `combined`), версия, ревизия; статичный баннер «Расчёт пока недоступен… рассмотрите всех…» (противоречит readiness) |
| `modal-run-409-invalid-status.png`, `modal-run-409-revision-conflict.png`, `modal-run-422.png` | 409/422 до выкатки: detail+trace без конфликта; ConflictPanel r14; field error |
| `modal-run-409-not-ready.png`, `modal-run-422-invalid-input.png` | новые 409/422: detail с missing-параметрами; field_errors «readiness» не к чему привязать |
| `calc-mock-superseded-top.png`, `calc-mock-superseded.png` | **мок** GET `/calculations`: «Результат расчёта r12» + бейдж «Устарел» + активная «Утвердить расчёт» + в деталях «Ревизия проекта r13» |
| `tab-draft.png`, `tab-validation.png`, `tab-reports.png`, `tab-jobs.png`, `tab-documents.png` | пустые состояния, блокировка финализации, история отчётов, задания; 9 вкладок |
| `mobile-comparables.png` | мобильный: степпер занимает экран; таблица ниже (метрики: 16 048 px / 874 px) |

### 8.3 Воспроизведение

- Дампы: `pw-dump.mjs` (GET-дампы → `api/*.json`), `pw-readiness.mjs` (POST `/readiness` read-only → `api/readiness.json`, `readiness-summary.txt`), `pw-ui.mjs` (9 вкладок, модалки поиска/ручного/approve/reject → `text/`, `shots/`), `pw-errors.mjs` (route-мок 409/422, высокие скриншоты, мок stale), `pw-postdeploy.mjs` (новые коды 409/422, дефолт `combined`), `pw-final.mjs` (мобильные метрики, финальное состояние).
- Живой 409 pre-deploy: `.cache/e2e/calc-fix-verify5.log` (22:54), `.cache/e2e/calc-409b.log` (22:48). После выкатки реальный POST не отправлялся.
- Сравнение deployed ↔ local frontend: sha256 совпал после нормализации CRLF для 7 файлов (`api.js`, `ProjectCalculation`, `ProjectComparables`, `forms.jsx`, `primitives.jsx`, `ProjectOverview`, `layout.jsx`).

### 8.4 Что НЕ проверено

- Полный прогон `check-render`, `playwright-ux-audit` (63/63), `browser-check`, `route-sweep`, `playwright-analytics-check` — не запускались (только чтение кода и сверка ожиданий).
- Роли кроме `appraiser` (org_admin, platform_admin); поведение при отсутствии прав; мобильные сценарии модалок/карточек.
- Реальный POST расчёта/поиска после выкатки; реальная финализация с warnings (вывод F-01 — по коду и контракту, не UI-прогон); реальный PATCH ассета; реальные `bulk`/`finish`/`PUT method` (только наличие маршрутов и кода; вызовы не делались).
- Карточка объекта через новый `objectcard` API (на 23:36 GET `/projects/{id}/objects/{id}` → 404 route_not_found; core-маршруты в рабочем дереве есть, но не выкачены; UI не вызывает), фото, история цен, дубли, карта.
- Поведение при ошибке `/knowledge/methods` (каталог недоступен) и при 0 аналогов/0 объекта — только по коду; сценарий с пустым проектом не создавался.
- Точная причина 403 `/organizations/.../members` кроме отсутствия `org.manage` в `/me.permissions`; в коде catch есть, консольная ошибка наблюдалась.
- Наличие `is_stale` в реальном ответе GET `/calculations` на стенде (расчётов нет; поле есть в коде рабочего дерева и в HEAD-модели).
