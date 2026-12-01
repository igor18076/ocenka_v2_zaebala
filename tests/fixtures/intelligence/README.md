# Синтетические фикстуры Intelligence Service

Каталог содержит **только вымышленные** документы и генератор. Реальные
документы клиентов здесь размещать запрещено (`AGENT_SPEC_v2.md` §1.2).

## Что генерируется

| Файл | Формат | Особенности |
|---|---|---|
| `synthetic.pdf` | PDF 1.7 | 3 страницы, текстовый слой с кириллицей (Type0/Identity-H + ToUnicode) |
| `synthetic.docx` | DOCX | абзацы + таблица, кириллица |
| `synthetic.xlsx` | XLSX | два листа, «показатель / значение» |
| `synthetic.txt` | TXT | UTF-8, кириллица |
| `synthetic.png` | PNG | только при наличии Pillow; для проверки честной деградации OCR |

Содержимое: «ООО Ромашка», «г. Тестовск, ул. Примерная, д. 1»,
кадастровый номер `77:01:0000001:1`, площадь `214,6`, дата оценки `01.03.2026`,
рыночная стоимость `23 200 000,00 руб.`.

## Генерация

```powershell
python tests/fixtures/intelligence/generate_fixtures.py --out .cache/intelligence-fixtures
```

## Загрузка в S3/MinIO (для сквозного сценария)

```powershell
$env:S3_ENDPOINT="http://127.0.0.1:9000"
$env:S3_ACCESS_KEY="ocenka"
$env:S3_SECRET_KEY="<пароль из .env>"
python tests/fixtures/intelligence/generate_fixtures.py `
  --out .cache/intelligence-fixtures --upload --bucket ocenka-core --prefix documents/synthetic
```

Команда печатает `sha256` каждого файла — он передаётся в
`document.extract.requested.v1` и/или `POST /internal/v1/extract`.

## Использование в тестах

Unit-тесты (`services/intelligence/tests/`) строят те же документы в памяти
функциями из `services/intelligence/tests/fixtures.py` — файлы на диске для
них не нужны.
