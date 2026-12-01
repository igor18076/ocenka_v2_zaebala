"""CLI сервиса: ``serve`` (по умолчанию), ``migrate``, ``healthcheck``.

Соответствует конвенции платформы о подкомандах для прикладных сервисов.
"""

from __future__ import annotations

import argparse
import os
import sys
import urllib.error
import urllib.request
from pathlib import Path

from app import SERVICE_NAME, SERVICE_VERSION
from app.config import StartupError, get_settings
from app.obs.logging import configure_logging, get_logger

SERVICE_ROOT = Path(__file__).resolve().parent.parent
ALEMBIC_INI = SERVICE_ROOT / "alembic.ini"
MIGRATIONS_DIR = SERVICE_ROOT / "migrations"


def _serve() -> int:
    import uvicorn  # noqa: PLC0415 - нужен только для режима serve

    settings = get_settings()
    configure_logging(settings.log_level)
    log = get_logger("app.cli")
    try:
        settings.require_runtime()
    except StartupError as exc:
        log.critical("startup validation failed", extra={"reason": str(exc)})
        return 2
    log.info(
        "starting http server",
        extra={"port": settings.http_port, "env": settings.env, "version": SERVICE_VERSION},
    )
    uvicorn.run(
        "app.main:app",
        host=settings.http_host,
        port=settings.http_port,
        log_config=None,
        access_log=False,
        timeout_graceful_shutdown=20,
        proxy_headers=False,
    )
    return 0


def _migrate() -> int:
    from alembic import command  # noqa: PLC0415
    from alembic.config import Config  # noqa: PLC0415

    settings = get_settings()
    configure_logging(settings.log_level)
    log = get_logger("app.cli")
    url = settings.migrate_db_url or settings.database_url
    if not url:
        log.critical("MIGRATE_DB_URL or DATABASE_URL must be set for migration")
        return 2
    config = Config(str(ALEMBIC_INI))
    config.set_main_option("script_location", str(MIGRATIONS_DIR))
    config.set_main_option("sqlalchemy.url", url.replace("%", "%%"))
    log.info("applying migrations", extra={"to": "head"})
    command.upgrade(config, "head")
    log.info("migrations applied")
    return 0


def _healthcheck() -> int:
    port = os.environ.get("HTTP_PORT") or str(get_settings().http_port)
    url = f"http://127.0.0.1:{port}/healthz"
    try:
        with urllib.request.urlopen(url, timeout=3) as response:  # noqa: S310 - локальный адрес
            return 0 if response.status == 200 else 1
    except (urllib.error.URLError, TimeoutError, OSError):
        return 1


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog=SERVICE_NAME, description="Ocenka Intelligence Service")
    parser.add_argument(
        "command",
        nargs="?",
        default="serve",
        choices=("serve", "migrate", "healthcheck"),
        help="serve (default) | migrate | healthcheck",
    )
    parser.add_argument("--version", action="store_true", help="print version and exit")
    args = parser.parse_args(argv)
    if args.version:
        print(SERVICE_VERSION)
        return 0
    if args.command == "migrate":
        return _migrate()
    if args.command == "healthcheck":
        return _healthcheck()
    return _serve()


if __name__ == "__main__":
    sys.exit(main())
