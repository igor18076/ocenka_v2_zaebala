# syntax=docker/dockerfile:1
# Report Service: python:3.13-slim + LibreOffice Writer для PDF + шрифты с кириллицей.
# Сборка из корня репозитория (см. compose.yaml: context: ., dockerfile: services/report/Dockerfile).

FROM python:3.13-slim AS runtime

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1 \
    PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    DEBIAN_FRONTEND=noninteractive \
    HOME=/home/report \
    LC_ALL=C.UTF-8 \
    LANG=C.UTF-8

RUN apt-get update \
    && apt-get install -y --no-install-recommends \
        libreoffice-writer \
        fonts-dejavu-core \
        fonts-liberation \
        libpq5 \
        ca-certificates \
    && rm -rf /var/lib/apt/lists/*

RUN groupadd --gid 10001 report \
    && useradd --uid 10001 --gid report --create-home --home-dir /home/report \
         --shell /usr/sbin/nologin report

WORKDIR /app

COPY services/report/requirements.txt ./requirements.txt
RUN pip install --no-cache-dir -r requirements.txt

COPY services/report/app ./app
COPY services/report/migrations ./migrations
COPY services/report/alembic.ini ./alembic.ini

# HOME нужен LibreOffice для профиля и временных файлов (headless-конвертация).
RUN mkdir -p /home/report/.config/libreoffice /home/report/.cache \
    && chown -R report:report /home/report /app

USER report

EXPOSE 8086

# exec: SIGTERM доходит до uvicorn, graceful shutdown обрабатывает потребитель и relay.
CMD ["sh", "-c", "exec python -m uvicorn app.main:app --host 0.0.0.0 --port \"${HTTP_PORT:-8086}\" --no-access-log --timeout-graceful-shutdown 25 --log-level warning"]
