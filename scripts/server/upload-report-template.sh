#!/usr/bin/env bash
# Загрузить DOCX-шаблон отчёта в MinIO (bucket S3_BUCKET_REPORT) и проверить SHA.
# Запускать на сервере из корня репозитория: bash scripts/server/upload-report-template.sh <file> <key>
# Пример: bash scripts/server/upload-report-template.sh \
#   infrastructure/report/templates/valuation_report_v1_v2.docx templates/valuation_report_v1/v2.docx
# Затем применить миграцию report (alembic upgrade head) — см. docs/runbooks/REPORT_TEMPLATES.md.
set -euo pipefail
FILE="${1:?usage: upload-report-template.sh <file> <s3-key>}"
KEY="${2:?usage: upload-report-template.sh <file> <s3-key>}"
cd /opt/ocenka
set -a; . ./.env; set +a
TMP="/tmp/ocenka-template-$(date -u +%Y%m%dT%H%M%SZ).docx"
docker cp "$FILE" "ocenka-report:$TMP"
docker compose exec -T report python - "$KEY" "$TMP" <<'PY'
import hashlib, os, sys, boto3
key, path = sys.argv[1], sys.argv[2]
data = open(path, "rb").read()
digest = hashlib.sha256(data).hexdigest()
s3 = boto3.client(
    "s3",
    endpoint_url=os.environ["S3_ENDPOINT"],
    aws_access_key_id=os.environ["S3_ACCESS_KEY"],
    aws_secret_access_key=os.environ["S3_SECRET_KEY"],
    region_name="us-east-1",
)
bucket = os.environ.get("S3_BUCKET_REPORT", "ocenka-report")
s3.put_object(
    Bucket=bucket, Key=key, Body=data,
    ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document",
)
head = s3.head_object(Bucket=bucket, Key=key)
print(f"uploaded {bucket}/{key}: bytes={len(data)} sha256={digest} etag={head['ETag']}")
PY
docker exec -u root "ocenka-report" rm -f "$TMP"
