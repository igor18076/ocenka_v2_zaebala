# Очистка данных и диска (2026-11-28)

Выполнено по указанию владельца: «удали все синтетические данные и всё лишнее».
Стенд тестовый, реальных пользовательских данных в нём не было — все проекты,
наблюдения и документы созданы автотестами и нагрузочными прогонами.

## 1. Что удалено

### ClickHouse (market)

| Таблица | Было строк | Стало |
|---|---:|---:|
| `listings_history` | 160 598 289 | 0 |
| `listings_current` | 38 905 865 | 0 |
| `observation_registry` | 44 198 289 | 0 |
| `ingest_staging` | 5 096 060 | 0 |
| `market_aggregates` | — | 0 |
| `market_dimensions` | — | 0 |

Дополнительно очищены системные журналы ClickHouse (`text_log` 8,69 ГиБ,
`query_log` 8,17 ГиБ и др.) — это служебные логи нагрузочных прогонов.
Каталог данных ClickHouse: **17,8 ГБ → 238 МБ**.

### PostgreSQL

- `ocenka_market`: `import_batches`, `import_queue`, `market_sources`
  (590 партий и связанные записи).
- `ocenka_core`: `projects` (174), `clients`, `legacy_imports`, `audit_events`,
  `notifications`, `jobs`, `job_events`, `inbox/outbox`, `idempotency_keys`,
  `report_artifacts` — каскадом удалены связанные объекты, документы, аналоги,
  расчёты, черновики, проверки, отчёты.
- `ocenka_report`: `artifacts`, `report_runs`, `inbox/outbox`.
- `ocenka_intelligence`: `extraction_runs`, `generation_runs`, `validation_runs`,
  `knowledge_documents`, `knowledge_chunks`, `inbox/outbox`.

Пользователи, организации, лицензии, роли и справочники (методики оценки,
шаблоны отчётов, правила) **сохранены** — без них нельзя войти и работать.

### S3 (MinIO)

Очищены все бакеты: `ocenka-market-raw`, `ocenka-market-parquet`,
`ocenka-market-quarantine`, `ocenka-core`, `ocenka-report`,
`ocenka-intelligence`. Каталог MinIO: **35 ГБ → 304 КБ** (временные файлы
удалённых объектов освободились после перезапуска контейнера).

### Docker

- Удалены осиротевшие тома restore-тестов: `restore-chdata` (53,6 ГБ),
  `restore-miniodata` (14,8 ГБ), `restore-pgdata` (0,2 ГБ).
- Тестовый кластер (`compose.test.yaml down -v`) и его тома.
- Кэш сборок: **62,1 ГБ → 0** (затем частично пересобран).
- Висячие образы (92,7 МБ).

Итог по Docker: **293 ГБ → 10,6 ГБ** (образы 8,5 ГБ, контейнеры 1,2 ГБ,
тома 0,66 ГБ).

### Файлы проекта (диск D)

- `backups/` — **74,4 ГБ** (тестовый полный бэкап: ClickHouse 28,6 ГБ + S3 45,7 ГБ).
  Бэкап удалён по указанию владельца; перед бетой его нужно создать заново:
  `bash scripts/backup.sh` (≈6 минут, RTO проверен).
- `.cache/scale` (26 ГБ), `.cache/bench-clean*`, `.cache/marketgen-*`,
  `.cache/accept-1m`, `.cache/etl-recovery` и прочие синтетические датасеты.
- Итог: **D: 140,8 → 243,5 ГБ свободно** (+102,7 ГБ).

## 2. Найден и исправлен дефект пустого стенда

После очистки `POST /internal/v1/analytics/aggregated` отвечал **500**: запрос
доминирующей валюты на пустой витрине возвращает ноль строк, а код считал это
ошибкой. Теперь пустая витрина — валидный ответ `count=0` (200), UI показывает
пустое состояние. Тест маршрутов обновлён: на стенде без проектов вкладки
пропускаются, а не помечаются провалом.

## 3. Что осталось сделать (нужны права администратора)

Данные удалены, но **C: не освободилась**: Docker Desktop хранит всё в
`docker_data.vhdx` (241,7 ГБ), а виртуальный диск **не сжимается автоматически**.
Сейчас C: — 11,8 ГБ свободно, хотя внутри Docker занято ~10,6 ГБ.

Сжать диск можно только из PowerShell **от имени администратора**:

```powershell
# 1) остановить Docker и WSL
wsl --shutdown

# 2) сжать виртуальный диск (вариант A — если есть модуль Hyper-V)
Optimize-VHD -Path "C:\Users\igor1\AppData\Local\Docker\wsl\disk\docker_data.vhdx" -Mode Full

# вариант B — без Hyper-V, через diskpart
diskpart
# в diskpart:
#   select vdisk file="C:\Users\igor1\AppData\Local\Docker\wsl\disk\docker_data.vhdx"
#   attach vdisk readonly
#   compact vdisk
#   detach vdisk
#   exit
```

После сжатия ожидаемое место на C:: **≈230 ГБ** (размер файла должен упасть
примерно до 10–12 ГБ).

Если сжимать не хочется — можно перенести образ Docker на D:
Docker Desktop → Settings → Resources → Advanced → Disk image location.
Но D сейчас 243,5 ГБ свободно, а образ 241,7 ГБ — места хватит впритык,
поэтому сжатие предпочтительнее.

## 3a. Дополнительно очищено на C: (без прав администратора)

- `%LOCALAPPDATA%\Temp` и `C:\Windows\Temp` — 16,1 ГБ временных файлов;
- кэш pip — 4 ГБ.

Итог: C: **11,1 → 28,8 ГБ свободно** (+17,7 ГБ). Остальное освободит только
сжатие `docker_data.vhdx` (см. §3).

Что ещё занимает C: (для полноты): Windows 42,2 ГБ, Program Files 30,2 ГБ,
Program Files (x86) 21,1 ГБ, ProgramData 19,1 ГБ, `hiberfil.sys` 12,8 ГБ,
`pagefile.sys` 6,5 ГБ, прочие данные пользователя в AppData (~50 ГБ, включая
браузерные кэши и профили). Отключение гибернации (`powercfg /h off`,
нужен администратор) освободит ещё 12,8 ГБ.

## 4. Как проверить, что стенд жив после очистки

```powershell
.\scripts\tasks.ps1 smoke                  # 4/4
node apps/web/tools/route-sweep.mjs --password <пароль>   # 10/10
```

Проверено после очистки: smoke 4/4, маршруты 10/10, аналитика отдаёт пустой
результат без ошибок. Сквозной E2E не запускался намеренно — он снова создал бы
синтетические проекты; его можно запустить перед бетой:
`.\scripts\tasks.ps1 test-e2e`.
