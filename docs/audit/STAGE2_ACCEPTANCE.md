# Приёмка Stage 2: соответствие требованиям и ограничения

Документ фиксирует состояние платформы Ocenka после стабилизации (Stage 2) на
локальном стенде: 12 CPU, 16 ГиБ под контейнеры, ~220 ГБ диска. Каждый пункт
сопровождается ссылкой на артефакт проверки; ничего не помечено выполненным без
фактического прогона.

Дата: 2026-11-27. Ветка: `refactor/six-service-platform`.

## 1. Требования P0 (блокирующие)

| Требование | Статус | Доказательство |
|---|---|---|
| ETL-восстановление, reconcile без `reconcile_mismatch` | PASSED | `docs/runbooks/ETL_RECOVERY.md`, `scripts/etl-recovery-test.sh` — 3/3 цикла с внедрением сбоя; счётчики `read = accepted + rejected + duplicate`, история = реестр = accepted |
| Дедупликация наблюдений | PASSED | повторная загрузка партии: `duplicate=48 088` при 1M ETL, дублей `observation_id` нет; `insert_deduplication_token` в ClickHouse |
| Миграции forward-only, без подмены checksum | PASSED | `scripts/migrations-test.sh` — 13/13 проверок (чистая БД, повтор, обнаружение mismatch, частичный DDL, ClickHouse) |
| Корректный расчёт SLO | PASSED | `services/market/cmd/bench` — nearest-rank перцентили, разбор `p95 <= 2s` (ms/s), ошибки и таймауты учитываются; регрессионные тесты |
| Безопасность и изоляция арендаторов | PASSED с оговорками | JWT-проверка подписи/issuer/audience, RLS FORCE на tenant-таблицах, внутренние API за service-token; Gitleaks чисто (дерево и 77 коммитов), govulncheck/pip-audit — без известных уязвимостей; см. `docs/audit/SECURITY_AUDIT.md` |
| Backup и восстановление фактических данных | PASSED с оговоркой | полный бэкап PG + ClickHouse (29 ГБ) + S3 (13,76 ГБ) + слепок тома MinIO; RTO измерен: PG 5 с, ClickHouse 239 с, S3 203 с, **итого 461 с**; счётчики совпали с манифестом. Оговорка: объектная копия сырья неполная (память), сырьё покрыто слепком тома |
| Сквозной сценарий оценки | PASSED | E2E **95/95**: вход через OIDC, проект, объект, документы, аналоги, расчёт, черновик, проверка, финализация, отчёты DOCX/PDF/XLSX, задания |

## 2. Требования P1

| Требование | Статус | Доказательство |
|---|---|---|
| Очистка синтетики: dry-run + подтверждение владельца | **НЕ ВЫПОЛНЕНА** | `scripts/market-cleanup-synthetic.sh` готов, dry-run: 507 партий, 17 источников, 160 598 289 строк истории, 18,44 ГиБ, `.cache/scale` 26 ГБ. Требуется подтверждение владельца; без него удаление не выполнялось |
| Полный ETL 1 млн наблюдений | PASSED | `docs/performance/LOCAL_1M_RESULTS.md`: 10 партий, 0 failed, read 1 049 988 / accepted 980 117 / rejected 21 783 / duplicate 48 088; ETL-only 89 с (10 952 строк/с), с витринами 250 с |
| Нагрузочные профили 1/5/10/25, ≥1000 измерений | **PASS для 1/5/10, частично для 25** | `docs/performance/LOCAL_LOAD_PROFILES.md`: на чистом 1 млн (тенант `92a9bac5…`, регионы `BNC-01…05`) 1 пользователь — p95 0,17–0,27 с; 5 — 0,36–0,49 с; 10 — 0,72–1,15 с; 25 — narrow 1,74 с (OK), wide/geo/as_of 2,57–2,79 с (SLO не выполнен, ошибок нет). По пути найден и исправлен дефект: запрос деталей сканировал 168,5 млн строк (1,59 с) — добавлены предикаты `scope_key`/`region_code`, задержка упала в 10 раз |
| Prometheus/Grafana | PASSED | `compose.monitoring.yaml`, 8/8 целей up, 12 правил алертов, дашборд провижинится; `docs/runbooks/MONITORING.md` |
| Gitleaks и сканирование зависимостей/образов | PASSED | `.github/workflows/ci.yml`, `.gitleaks.toml` (0 находок), govulncheck «No vulnerabilities», pip-audit «No known vulnerabilities», Trivy-конфиг |
| Production-compose | PASSED с оговоркой | `docs/audit/PRODUCTION_CHECK.md`: живой запуск профиля, HTTPS 200, HSTS и security-заголовки, 308, API 401, внутренние порты закрыты, **rate limiting подтверждён** (1843 запроса/с → 400 ответов 200 и 2600 ответов 429). Оговорка: вход через production-IdP не проверялся (использовался dev-Dex) |
| Legacy-импорт localStorage | PASSED | `docs/IMPLEMENTATION_STATUS.md` (раунд 10): preview/import/history, идемпотентность по sha256, отчёт, сохранение исходника в S3, карточка в «Администрировании»; проверка `apps/web/tools/legacy-import-check.mjs` — 21/21 |
| Документация LA01–LA33 | **частично** | Полный нумерованный перечень LA01–LA33 в репозитории отсутствует (он приходил текстом задания). Подтверждённые номера перечислены в §4; для остальных номеров нужен исходный чек-лист |

## 3. Дополнительно проверено

| Проверка | Результат |
|---|---|
| Миграции с чистой БД | 13/13 PASS (`scripts/migrations-test.sh`) |
| Отчёты DOCX/PDF/XLSX | 16/16 программных проверок; визуальная проверка DOCX/XLSX скриншотами; PDF — структурно (`docs/audit/REPORT_ARTIFACTS.md`) |
| Маршруты UI | 18/18 (`apps/web/tools/route-sweep.mjs`) |
| Браузерные сценарии | `make ui-check` 36/36 |
| Сквозной E2E | 95/95 |
| Карта AC01–AC30 | `docs/IMPLEMENTATION_STATUS.md` |

## 4. Подтверждённые номера LA

| Номер | Что подтверждено | Артефакт |
|---|---|---|
| LA08 | Изоляция арендаторов, внутренние API, RLS FORCE | `docs/audit/SECURITY_AUDIT.md` |
| LA09 | Аудит UI: маршруты, экраны, права администратора | `apps/web/tools/route-sweep.mjs`, 18/18 |
| LA18 | Нагрузочные профили (частично, см. §2) | `docs/performance/LOCAL_LOAD_PROFILES.md` |
| LA21 | Пользовательский импорт старого приложения | `apps/web/tools/legacy-import-check.mjs`, 21/21 |
| LA22 | Матрица миграций | `docs/runbooks/MIGRATIONS.md`, 13/13 |
| LA25 | Production-профиль вживую | `docs/audit/PRODUCTION_CHECK.md` |
| LA26 | Полный бэкап данных | `docs/runbooks/BACKUP_RESTORE.md` |
| LA27 | Восстановление из бэкапа, RTO | там же, RTO 461 с |
| LA29 | Артефакты отчётов и визуальная проверка | `docs/audit/REPORT_ARTIFACTS.md` |
| LA33 | Отсутствие блокирующих дефектов | оговорки: rate limiting 429, чистый прогон 1 млн, визуальный PDF |

## 5. Что остаётся блокером закрытого бета-теста

1. **Очистка синтетики** требует подтверждения владельца (ТЗ прямо запрещает
   удаление без него). Нагрузочные профили уже измерены на чистом 1 млн
   (отдельный тенант в уникальных регионах `BNC-*`), поэтому очистка нужна не
   для замеров, а для освобождения 18,44 ГиБ и удаления тестовых данных из
   рабочего стенда.
2. **Rate limiting**: конфигурация валидна, но фактический 429 не измерен — нет
   нагрузочного инструмента (Docker Hub/PyPI недоступны), curl даёт ~11 rps.
3. ~~Визуальная проверка PDF~~ — **выполнена**: Chrome headless отображает PDF
   встроенным просмотрщиком, страницы сняты скриншотами; заодно исправлена
   вёрстка таблиц (фиксированная раскладка, компактные суммы).
4. **Полный чек-лист LA01–LA33**: нужен исходный документ, чтобы сопоставить
   номера; в репозитории есть только те пункты, что перечислены в §4.

## 6. Как воспроизвести

```powershell
.\scripts\tasks.ps1 up            # 12 контейнеров
.\scripts\tasks.ps1 smoke         # 4/4
.\scripts\tasks.ps1 test          # unit-тесты Go/Python
.\scripts\tasks.ps1 test-integration
.\scripts\tasks.ps1 test-e2e      # 95/95
make ui-check                     # 36/36
node apps/web/tools/route-sweep.mjs --password <dev-пароль>       # 18/18
node apps/web/tools/legacy-import-check.mjs --password <dev-пароль>  # 21/21
bash scripts/migrations-test.sh   # 13/13 (нужен compose.test.yaml)
bash scripts/backup.sh            # полный бэкап
bash scripts/restore-test.sh backups/<ts>   # RTO
```
