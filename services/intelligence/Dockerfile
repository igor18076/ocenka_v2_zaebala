# Intelligence Service — Python 3.13, непривилегированный пользователь.
# Сборка не компилирует ничего «лишнего»: только wheels из requirements.txt.
FROM python:3.13-slim

ENV PYTHONUNBUFFERED=1 \
    PYTHONDONTWRITEBYTECODE=1 \
    PIP_NO_CACHE_DIR=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    PYTHONPATH=/app

# tini — корректная передача SIGTERM/SIGCHLD (graceful shutdown).
# tesseract-ocr (+rus) нужен только для OCR; сама OCR-функция выключена по
# умолчанию (OCR_ENABLED=false) и честно деградирует, если бинарника нет.
ARG INSTALL_OCR=true
RUN set -eux; \
    apt-get update; \
    apt-get install -y --no-install-recommends tini; \
    if [ "$INSTALL_OCR" = "true" ]; then \
        apt-get install -y --no-install-recommends tesseract-ocr tesseract-ocr-rus; \
    fi; \
    rm -rf /var/lib/apt/lists/*

WORKDIR /app

COPY services/intelligence/requirements.txt /app/requirements.txt
RUN pip install --no-cache-dir -r /app/requirements.txt

COPY services/intelligence /app

RUN groupadd --system --gid 10001 ocenka \
    && useradd --system --uid 10001 --gid ocenka --home /app --shell /usr/sbin/nologin ocenka \
    && chown -R ocenka:ocenka /app

USER 10001:10001

EXPOSE 8085

ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["python", "-m", "app.cli", "serve"]
