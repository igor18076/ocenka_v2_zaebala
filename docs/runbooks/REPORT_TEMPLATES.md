# Шаблоны отчётов (report service)

## Текущее состояние (2026-12-17 01:35 UTC)

Системный шаблон `valuation_report_v1` имеет две версии:

| Версия | S3-ключ | Статус | Назначение |
|---|---|---|---|
| 1 (`…00ad`) | `builtin:neutral` | `requires_review` | историческая: встроенный нейтральный рендерер (осталась у старых отчётов) |
| **2 (`…00ae`)** | `templates/valuation_report_v1/v2.docx` | `requires_review` | **DOCX-шаблон**: титульный лист, «Общие сведения», «Методические основания и порядок подготовки», «Состав отчёта» + `{{REPORT_BODY}}`, «Подписи» |

- Файл в репозитории:
  `infrastructure/report/templates/valuation_report_v1_v2.docx`
  (38 987 Б, SHA-256 `7674e9c58a44839ca2a14ccb1ba80ffe24a5b80af286e2621251a4f702b4f618`).
- Генератор шаблона: `infrastructure/report/templates/build_valuation_report_v1_v2.py`
  (python-docx; пересборка меняет байты/хеш — для новой версии нужна новая
  миграция и новый S3-ключ, см. ниже).
- Миграция: `services/report/migrations/versions/0005_valuation_template_v2.py`
  (применена; `alembic_version = 0005_valuation_template_v2`).
- Шаблон загружен в bucket `S3_BUCKET_REPORT` (`ocenka-report`) по ключу
  `templates/valuation_report_v1/v2.docx`; report-сервис проверяет SHA-256
  перед использованием (`template_checksum_mismatch` при расхождении).
- Статус шаблона остаётся **`requires_review`**: новый отчёт получает
  предупреждение `template_requires_review` (без
  `neutral_template_used`/`neutral_template_requires_review`). Это честная
  пометка: **методическая и юридическая проверка шаблона не проводилась**,
  электронная подпись не применяется.

## Проверка (реальные данные, 17.12 UTC)

Черновые отчёты проекта №2 (`223bc298-d8db-41da-bf1e-5ffcf54c83dc`,
FINALIZED, ревизия 30) через UI/API:

| Отчёт | Форматы | template_version | warnings | Артефакты |
|---|---|---|---|---|
| `a1e68c05-4514-4fc9-bb3e-bdec901e3672` | docx, xlsx | 2 | `template_requires_review` | DOCX 44 683 Б (sha `77c97f79…`), XLSX 11 088 Б |
| `675c0cd2-a0f6-40b8-a039-c87e1f91ed35` | pdf, docx | 2 | `template_requires_review` | PDF 313 737 Б (`%PDF-`, sha `7f89de55…`) |

- В DOCX: титульный лист «ОТЧЁТ ОБ ОЦЕНКЕ», реквизиты, «Проект шаблона отчёта.
  Требует проверки методики и оформления», «Общие сведения», «Методические
  основания и порядок подготовки», «Состав отчёта», разделы 1–10 отчёта,
  «Подписи»; неразрешённых `{{…}}` — **0**; встроенный нейтральный рендерер
  не используется.
- XLSX не зависит от DOCX-шаблона (листы «Расчёт»/«Аналоги»/«Проверка»),
  PDF формируется из DOCX с тем же шаблоном.
- Проект остался FINALIZED, новые отчёты имеют стадию `draft`; старые
  финальные отчёты не пересобирались и остаются на `system.neutral`/
  исторических версиях (перегенерация — только из `FINALIZING`, отдельным
  решением владельца).
- Report unit-тесты: **119 passed** (pytest в контейнере report; монтирование
  репозитория; предупреждения — httpx deprecation и read-only cache).
- Доступные плейсхолдеры — `PLACEHOLDER_FIELDS` в
  `services/report/app/rendering/docx_renderer.py`; поддерживаются только
  `{{...}}` и маркер `{{REPORT_BODY}}`, произвольная Word-логика не
  исполняется.

## Применение в новом окружении

Порядок важен: **сначала файл в S3, затем миграция** (иначе отчёт получит
`template_requires_review` + fallback/`template_version_missing_fallback`).

```bash
# 1) загрузить шаблон в MinIO (на сервере, из корня репозитория)
bash scripts/server/upload-report-template.sh \
  infrastructure/report/templates/valuation_report_v1_v2.docx \
  templates/valuation_report_v1/v2.docx
# 2) применить миграцию report (роль-владелец; MIGRATE_DB_URL)
cd /opt/ocenka && set -a && . ./.env && set +a
docker compose run --rm \
  -e "MIGRATE_DB_URL=postgresql://ocenka_report_owner:${REPORT_DB_OWNER_PASSWORD}@postgres:5432/ocenka_report" \
  -v "$PWD/services/report/migrations:/app/migrations:ro" \
  report alembic upgrade head </dev/null
# 3) проверить запись
docker compose exec -T postgres psql -U "$POSTGRES_SUPERUSER" -d ocenka_report -tA -F ' | ' \
  -c "select t.code, v.version, v.s3_key, v.status, v.sha256 from templates t join template_versions v on v.template_id=t.id where t.code='valuation_report_v1' order by v.version;"
```

На сервере `home` миграция 0005 применена через монтирование каталога
миграций; **образ `ocenka/report:local` пересобран 17.12 01:45 UTC** и
включает `/app/migrations/versions/0005_valuation_template_v2.py`; контейнер
healthy, `/readyz` 200. В репозитории файл миграции присутствует, поэтому
свежая сборка образа также включает его.

## Изменение/утверждение шаблона

1. Не редактировать v2 «на месте»: `template_versions` неизменяемы
   (триггер), а SHA-256 привязан к файлу. Новая редакция = новый файл + новый
   S3-ключ (`templates/valuation_report_v1/v3.docx`) + новая миграция
   (`0006_…`, `version=3`, новый `sha256`, `status` по решению владельца).
2. Загрузить файл скриптом `scripts/server/upload-report-template.sh`, затем
   применить миграцию; проверить черновой отчёт (template_version=3,
   warnings, DOCX/PDF).
3. После методической проверки/утверждения владелец решает, менять ли статус
   на `verified` (отдельной контролируемой миграцией/процедурой) и можно ли
   перегенерировать финальные отчёты; автоматически статус не меняется.
4. Откат — только вперёд: зарегистрировать новую версию/исправляющую
   миграцию; v2 не удаляется.

## Ограничения

- Методические тексты/формулировки не заменяют заключение оценщика; шаблон
  помечен как проект, требующий проверки методики и оформления.
- Электронная подпись не реализована; документ не является подписанным.
- Шрифт `DejaVu Sans` (в образе report установлены `fonts-dejavu-core` и
  `fonts-liberation`); при открытии в Word без DejaVu возможна подстановка
  шрифта.
- Старые final-отчёты остаются на прежних версиях шаблона; их перегенерация
  не выполнялась.
