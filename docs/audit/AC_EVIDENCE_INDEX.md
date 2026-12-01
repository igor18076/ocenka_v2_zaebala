# Индекс доказательств AC01–AC30

Каждая строка — где именно лежит доказательство и какой командой оно
воспроизводится. Статусы совпадают с `docs/IMPLEMENTATION_STATUS.md` §3.

Общие команды:

```bash
make up                      # 6 сервисов + инфраструктура (12 контейнеров)
go test ./libs/... ./services/...                          # unit
go test -tags=integration ./tests/integration/...          # integration (compose.test.yaml)
go run ./tests/e2e/cmd/e2e -base http://localhost:8080 -password "$OIDC_DEV_USER_PASSWORD"
make ui-check                                              # браузер (Chrome headless)
docker compose run --rm --no-deps -v "$PWD:/work" -w /work/services/report \
  --entrypoint pytest report -q                            # report pytest
docker compose run --rm --no-deps -v "$PWD:/work" -w /work/services/intelligence \
  --entrypoint sh intelligence -c "unset INTERNAL_SERVICE_TOKEN; pytest -q"   # intelligence pytest
```

| AC | Статус | Доказательство | Воспроизведение |
|---|---|---|---|
| AC01 | ✅ | 12 контейнеров healthy, UI через Caddy (`/` → 200) | `docker compose ps`, `curl -I http://localhost:8080/` |
| AC02 | ✅ | E2E AC02 (4 проверки), 5 пользователей / 2 организации | E2E, `GET /api/v1/me` без сессии → 401 |
| AC03 | ✅ | E2E AC03 (2); integration: `TestTenantIsolationIDOR` (core), `TestControlForeignTenantDenied`, `TestRLSHidesForeignTenantRows`; `docs/audit/SECURITY_CHECKS.md` | E2E + integration |
| AC04 | ✅ | E2E AC04 (4), `TestControlLicenseSeatLimitAtomic`, `TestControlQuotaIdempotencyAndLimits` | E2E + integration |
| AC05 | ✅ | E2E AC05 (3), `expected_revision`; integration `TestProjectLifecycleAndRevisions` | E2E + integration |
| AC06 | ✅ | E2E AC06 (9); integration `TestDocumentUploadChecksumAndDedup` | E2E + integration |
| AC07 | ✅ | E2E AC07 (4): импорт CSV, сверка, дедуп, поиск | E2E |
| AC08 | ✅ | E2E AC08 (7): кандидаты, утверждение, снимок не меняется | E2E |
| AC09 | ✅ | E2E AC09 (6) + golden-тесты valuation (`25 640 792 / 13 093 461 / 28 577 982 / 25 267 216 ₽`) | `go test ./services/valuation/...`, E2E |
| AC10 | ✅ | E2E AC10 (3): черновик без LLM, evidence_ids | E2E |
| AC11 | ✅ | E2E AC11 (8); integration `TestFinalizeRequiresWarningAcknowledgement`, `TestStateMachineBlocksFinalize` | E2E + integration |
| AC12 | ✅ | E2E AC12 (6): DOCX/PDF/XLSX, магические байты, кириллица | E2E, `docs/audit/SECURITY_CHECKS.md` |
| AC13 | ✅ | E2E AC13 (3): новая ревизия, старый отчёт байт-в-байт | E2E + integration |
| AC14 | ✅ | E2E AC14 (2); integration `TestEventDeduplicationAndStaleRevision`, `TestControlSessionLifecycle` | E2E + integration |
| AC15 | ✅ | E2E AC15 (2); integration `TestAuditAppendOnly`, `TestControlAuditTraceAndAppendOnly` | E2E + integration |
| AC16 | ✅ (с ограничениями) | `scripts/legacy-import`, `docs/runbooks/LEGACY_IMPORT.md` | dry-run + импорт 7 проектов |
| AC17 | ✅ | `scripts/backup.sh`, `scripts/restore-test.sh` | backup → restore-test, счётчики |
| AC18 | ✅ | unit (21 пакет), integration, smoke 4/4, E2E 95/95, `docs/audit/SECURITY_CHECKS.md` | все команды выше |
| AC19 | ✅ | E2E: извлечение PDF/DOCX/XLSX; intelligence pytest: `test_image_with_tesseract_recognizes_russian`, `test_pdf_with_text_layer_extracts_pages` | E2E + intelligence pytest |
| AC20 | ✅ | `docs/audit/PARITY_MATRIX.md`: 58 ✅ / 0 🟡 / 16 🔁 / 0 ❌ | ревизия матрицы |
| AC21 | ✅ | E2E: ClickHouse + S3 raw/Parquet + PostGIS | E2E |
| AC22 | ✅ | E2E: staging, manifests, quarantine, сверка счётчиков | E2E |
| AC23 | ✅ | `TestMarketServiceIntegration` (сценарий отмены в середине импорта → cancelled → resume с чекпоинта) | integration |
| AC24 | ✅ | `TestMarketServiceIntegration` (новая версия наблюдения → `listings_current` обновляется) | integration |
| AC25 | 🟡 | E2E AC25 (3): keyset-курсор, гео; `MARKET_BENCHMARK.md` §21–22 (p95 1.83 с на 103.6M) | E2E + `market-bench` |
| AC26 | ✅ | E2E AC26: подмена tenant → 422; integration: изоляция | E2E + integration |
| AC27 | ✅ | `scripts/backup.sh` + `restore-test.sh`, `docs/runbooks/BACKUP_RESTORE.md` | backup → restore-test |
| AC28 | 🟡 | `scripts/market-scale-test.sh`, отчёты `docs/performance/market-scale-*.json`, `MARKET_BENCHMARK.md` §20–21 | `make market-scale SCALE=30000000` |
| AC29 | ⛔ blocked | `docs/runbooks/AC29_160M_ACCEPTANCE.md`, `STAND_160M.md`, `scripts/stand-preflight.sh`; query-SLO 103.6M (§22) | `bash scripts/stand-preflight.sh --run` на стенде |
| AC30 | 🟡 | `MARKET_DATA_PLATFORM.md` §15.1 (sizing 1B, шардирование, RTO) | ревизия плана |

## Что означает «blocked» и «частично»

- **AC29** — не «сделано» и не «не сделано»: сценарий, пороги и preflight готовы,
  но прогона 160M на выделенном железе не было; экстраполяция не считается
  доказательством SLO.
- **AC25/AC28** — SLO поиска измерен до 103.6M (SLO ≤ 2 с выполняется), ETL
  подтверждён до 43.5M; 160M не прогонялся.
- **AC30** — plan-only: sizing и шардирование рассчитаны по фактическим
  bytes/row, прогона 1B не было.
> **Примечание.** Сгенерированные артефакты тестовых прогонов (JSON-отчёты и образцы отчётов) удалены из репозитория по требованию владельца: данные будут загружаться из реального источника. Числа и методика в этом документе сохранены как исторические результаты тестового стенда.
