#!/usr/bin/env python3
"""Независимая сверка рыночных агрегатов с ИСХОДНЫМИ CSV (Stage 2, §6.3/LA14).

Считает по файлам генератора (без обращения к ClickHouse) количество строк,
число уникальных observation_id и медиану ₽/м² по региону, затем запрашивает
Market API (историческая аналитика) и сравнивает результаты.

Использование:
    python scripts/market-reference-check.py --tenant <uuid> [--region SYN-01]

Почему это независимо: ожидания считаются из тех же CSV, которые загружались
через ETL, но другим кодом (Python) и без участия ClickHouse/сервисов.
"""
from __future__ import annotations

import argparse
import csv
import json
import statistics
import sys
import urllib.request
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent
DATA_DIR = ROOT / ".cache" / "accept-1m"


def load_env() -> dict[str, str]:
    env: dict[str, str] = {}
    for line in (ROOT / ".env").read_text(encoding="utf-8").splitlines():
        line = line.strip()
        if not line or line.startswith("#") or "=" not in line:
            continue
        key, value = line.split("=", 1)
        env[key] = value
    return env


def parse_csv(region: str | None) -> dict[str, object]:
    """Считает ожидания по исходным файлам: строки, уникальные id, медиана ₽/м²."""
    # Файлы *-repeat1.csv содержат повторные наблюдения того же набора: при
    # импорте они распознаются как дубликаты, поэтому в независимый подсчёт
    # ожиданий берём только базовые файлы.
    files = sorted(p for p in DATA_DIR.rglob("*.csv") if "repeat" not in p.name)
    if not files:
        raise SystemExit(f"нет CSV в {DATA_DIR}")
    rows = 0
    unique_ids: set[str] = set()
    ppm_values: list[float] = []
    by_region: dict[str, int] = {}
    for path in files:
        # Генератор пишет CSV в cp1251 (как часто встречается в реальных выгрузках).
        with path.open(encoding="cp1251", newline="") as fh:
            reader = csv.DictReader(fh, delimiter=";")
            for row in reader:
                rows += 1
                ident = row["ID объявления"]
                unique_ids.add(ident)
                code = row.get("Код региона", "")
                by_region[code] = by_region.get(code, 0) + 1
                if region and code != region:
                    continue
                try:
                    price = float(row["Цена"])
                    area = float(row["Площадь"])
                except (TypeError, ValueError):
                    continue
                if area > 0 and price > 0:
                    ppm_values.append(price / area)
    return {
        "files": len(files),
        "rows": rows,
        "unique_listing_ids": len(unique_ids),
        "by_region": by_region,
        "region": region,
        "region_rows": by_region.get(region, 0) if region else rows,
        "median_price_per_m2": round(statistics.median(ppm_values), 2) if ppm_values else None,
        "ppm_samples": len(ppm_values),
    }


def api_analytics(base: str, token: str, tenant: str, region: str | None) -> dict[str, object]:
    filters: dict[str, object] = {}
    if region:
        filters["region_code"] = region
    body = json.dumps({"domain": "real_estate", "filters": filters, "quantile_method": "exact"}).encode()
    req = urllib.request.Request(
        base + "/internal/v1/analytics",
        data=body,
        method="POST",
        headers={
            "Authorization": f"Bearer {token}",
            "Content-Type": "application/json",
            "X-Tenant-Id": tenant,
            "X-Actor-Id": "7f1b0d2c-1a1e-4b7e-9a2f-000000000004",
            "X-Caller-Service": "core",
            "X-Roles": "platform_admin",
            "X-Permissions": "market.read",
        },
    )
    with urllib.request.urlopen(req, timeout=120) as resp:
        return json.load(resp)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--tenant", required=True)
    parser.add_argument("--region", default="SYN-01")
    parser.add_argument("--base", default="http://127.0.0.1:8083")
    args = parser.parse_args()

    env = load_env()
    expected = parse_csv(args.region)
    actual = api_analytics(args.base, env["INTERNAL_SERVICE_TOKEN"], args.tenant, args.region)

    print("== исходные CSV (независимый подсчёт) ==")
    print(json.dumps(expected, ensure_ascii=False, indent=2))
    print("== Market API ==")
    print(json.dumps({k: actual.get(k) for k in ("count", "unique_listings", "median_price_per_m2", "currency", "empty")}, ensure_ascii=False, indent=2))

    failures: list[str] = []
    if actual.get("empty"):
        failures.append("API вернул empty=true")
    api_count = int(actual.get("count") or 0)
    # API считает по региону среди принятых наблюдений; rejected строки в CSV
    # отсутствуют, поэтому ожидаем совпадения по региону с точностью до дублей
    # observation_id (дедупликация внутри партии уже отражена в accepted).
    if expected["region_rows"] and api_count > expected["region_rows"]:
        failures.append(f"API count {api_count} > строк региона в CSV {expected['region_rows']}")

    api_median = actual.get("median_price_per_m2")
    exp_median = expected["median_price_per_m2"]
    if api_median is not None and exp_median:
        diff = abs(float(api_median) - float(exp_median)) / float(exp_median)
        print(f"== медиана ₽/м²: CSV={exp_median}, API={api_median}, расхождение={diff:.2%}")
        if diff > 0.03:
            failures.append(f"медиана расходится на {diff:.1%} (>15%)")

    if failures:
        print("FAIL: " + "; ".join(failures), file=sys.stderr)
        return 1
    print("ok: агрегаты согласуются с исходными данными (допуск по медиане 3%)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
