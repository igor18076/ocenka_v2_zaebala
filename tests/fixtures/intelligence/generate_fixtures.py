"""Генератор синтетических фикстур Intelligence Service.

Создаёт валидные PDF/DOCX/XLSX/TXT с кириллицей и (опционально) загружает их
в S3/MinIO под указанный префикс, чтобы прогнать сквозной сценарий извлечения
без реальных документов клиентов.

Примеры:

```powershell
# только файлы
python tests/fixtures/intelligence/generate_fixtures.py --out .cache/intelligence-fixtures

# файлы + загрузка в MinIO/S3 (нужны переменные S3_*)
$env:S3_ENDPOINT="http://127.0.0.1:9000"
$env:S3_ACCESS_KEY="ocenka"; $env:S3_SECRET_KEY="..."
python tests/fixtures/intelligence/generate_fixtures.py --out .cache/intelligence-fixtures `
  --upload --bucket ocenka-core --prefix documents/synthetic
```

Данные фикстур вымышлены: «ООО Ромашка», «г. Тестовск», кадастровый номер
«77:01:0000001:1». Использование реальных документов клиентов запрещено.
"""

from __future__ import annotations

import argparse
import hashlib
import os
import sys
from pathlib import Path

FIXTURES_DIR = Path(__file__).resolve().parent
REPO_ROOT = FIXTURES_DIR.parents[2]
SERVICE_TESTS = REPO_ROOT / "services" / "intelligence" / "tests"
if str(SERVICE_TESTS) not in sys.path:
    sys.path.insert(0, str(SERVICE_TESTS))

from fixtures import iter_fixtures, make_image  # noqa: E402


def generate(out_dir: Path) -> list[tuple[Path, str]]:
    out_dir.mkdir(parents=True, exist_ok=True)
    written: list[tuple[Path, str]] = []
    for name, data, mime in iter_fixtures():
        path = out_dir / name
        path.write_bytes(data)
        written.append((path, mime))
    try:
        image = make_image("OCENKA 12345")
    except Exception:  # noqa: BLE001 - Pillow может отсутствовать
        image = None
    if image:
        path = out_dir / "synthetic.png"
        path.write_bytes(image)
        written.append((path, "image/png"))
    return written


def upload(paths: list[tuple[Path, str]], bucket: str, prefix: str) -> None:
    import boto3  # noqa: PLC0415 - опциональная зависимость (есть в requirements)

    endpoint = os.environ.get("S3_ENDPOINT")
    access_key = os.environ.get("S3_ACCESS_KEY")
    secret_key = os.environ.get("S3_SECRET_KEY")
    if not endpoint or not access_key or not secret_key:
        raise SystemExit("S3_ENDPOINT/S3_ACCESS_KEY/S3_SECRET_KEY must be set for --upload")
    client = boto3.client(
        "s3",
        endpoint_url=endpoint,
        aws_access_key_id=access_key,
        aws_secret_access_key=secret_key,
        region_name=os.environ.get("S3_REGION", "us-east-1"),
    )
    for path, mime in paths:
        key = f"{prefix.rstrip('/')}/{path.name}"
        data = path.read_bytes()
        client.put_object(Bucket=bucket, Key=key, Body=data, ContentType=mime)
        print(f"uploaded s3://{bucket}/{key} sha256={hashlib.sha256(data).hexdigest()}")


def main() -> int:
    parser = argparse.ArgumentParser(description="Synthetic Intelligence fixtures generator")
    parser.add_argument("--out", default=str(REPO_ROOT / ".cache" / "intelligence-fixtures"))
    parser.add_argument("--upload", action="store_true")
    parser.add_argument("--bucket", default=os.environ.get("S3_BUCKET_CORE", "ocenka-core"))
    parser.add_argument("--prefix", default="documents/synthetic")
    args = parser.parse_args()

    out_dir = Path(args.out)
    written = generate(out_dir)
    for path, mime in written:
        data = path.read_bytes()
        print(f"{path} mime={mime} bytes={len(data)} sha256={hashlib.sha256(data).hexdigest()}")
    if args.upload:
        upload(written, args.bucket, args.prefix)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
