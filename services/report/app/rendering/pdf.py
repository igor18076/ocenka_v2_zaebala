"""PDF через LibreOffice headless (``soffice``) с изоляцией и проверкой файла.

Требования ТЗ 4.6: проверенный локальный конвертер в контейнере ``report``,
таймаут (``REPORT_RENDER_TIMEOUT_SECONDS``), изолированная временная директория
(``tempfile.mkdtemp`` + удаление), проверка выходного файла (существует,
размер > 0, начинается с ``%PDF-``), поддержка кириллицы за счёт установленных
шрифтов (``fonts-dejavu-core``/``fonts-liberation`` в Dockerfile).

Фиктивный PDF не возвращается: при недоступном конвертере или ошибке
конвертации рендеринг завершается ошибкой ``renderer_unavailable`` /
``pdf_conversion_failed``.
"""

from __future__ import annotations

import logging
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

from app.rendering.errors import RenderError

logger = logging.getLogger("app.render.pdf")

PDF_MAGIC = b"%PDF-"
OUTPUT_NAME = "report.pdf"


class PdfConverter:
    """Обёртка над ``soffice --headless --convert-to pdf``."""

    def __init__(
        self,
        *,
        soffice_bin: str = "",
        timeout_seconds: int = 120,
        env: dict[str, str] | None = None,
    ) -> None:
        self._configured_bin = soffice_bin.strip()
        self._timeout_seconds = max(1, int(timeout_seconds))
        self._env = dict(env) if env is not None else None
        self._resolved: str | None = None

    # --- доступность -----------------------------------------------------

    def resolve_binary(self) -> str | None:
        if self._resolved is not None:
            return self._resolved or None
        candidates: list[str] = []
        if self._configured_bin:
            candidates.append(self._configured_bin)
        for name in ("soffice", "libreoffice", "soffice.bin"):
            found = shutil.which(name)
            if found:
                candidates.append(found)
        for candidate in candidates:
            if os.path.isfile(candidate) and os.access(candidate, os.X_OK):
                self._resolved = candidate
                return candidate
        self._resolved = ""
        return None

    def available(self) -> tuple[bool, str]:
        """Готовность конвертера для ``/readyz``."""

        binary = self.resolve_binary()
        if binary:
            return True, binary
        if self._configured_bin:
            return False, f"soffice не найден по REPORT_SOFFICE_BIN={self._configured_bin!r}"
        return False, "soffice/libreoffice не найден в PATH"

    # --- конвертация -----------------------------------------------------

    def convert(self, docx_bytes: bytes) -> bytes:
        binary = self.resolve_binary()
        if binary is None:
            raise RenderError(
                "renderer_unavailable",
                "LibreOffice (soffice) недоступен: PDF не сформирован",
                retryable=True,
            )
        if not docx_bytes:
            raise RenderError("pdf_empty_source", "пустой DOCX для конвертации")

        workdir = tempfile.mkdtemp(prefix="ocenka-report-pdf-")
        try:
            source = os.path.join(workdir, "report.docx")
            outdir = os.path.join(workdir, "out")
            profile = os.path.join(workdir, "profile")
            os.makedirs(outdir, exist_ok=True)
            os.makedirs(profile, exist_ok=True)
            with open(source, "wb") as handle:
                handle.write(docx_bytes)

            env = dict(self._env if self._env is not None else os.environ)
            # Изоляция профиля и домашней директории LibreOffice: параллельные
            # конвертации не должны конфликтовать за ~/.config.
            env.update(
                {
                    "HOME": workdir,
                    "TMPDIR": workdir,
                    "XDG_CACHE_HOME": os.path.join(workdir, "cache"),
                    "XDG_CONFIG_HOME": os.path.join(workdir, "config"),
                    "SAL_USE_VCLPLUGIN": "svp",
                    "SAL_DISABLE_OPENCL": "1",
                }
            )
            os.makedirs(env["XDG_CACHE_HOME"], exist_ok=True)
            os.makedirs(env["XDG_CONFIG_HOME"], exist_ok=True)

            command = [
                binary,
                "--headless",
                "--norestore",
                "--nologo",
                "--nolockcheck",
                "--nodefault",
                "--nofirststartwizard",
                f"-env:UserInstallation={Path(profile).as_uri()}",
                "--convert-to",
                "pdf:writer_pdf_Export",
                "--outdir",
                outdir,
                source,
            ]
            logger.info(
                "converting docx to pdf",
                extra={"event": "pdf_convert"},
            )
            try:
                completed = subprocess.run(
                    command,
                    capture_output=True,
                    timeout=self._timeout_seconds,
                    env=env,
                    cwd=workdir,
                    check=False,
                )
            except subprocess.TimeoutExpired as exc:
                raise RenderError(
                    "pdf_conversion_timeout",
                    f"LibreOffice не завершил конвертацию за {self._timeout_seconds} с",
                    retryable=True,
                ) from exc
            except OSError as exc:
                raise RenderError(
                    "renderer_unavailable",
                    f"не удалось запустить {binary}: {exc.__class__.__name__}",
                    retryable=True,
                ) from exc

            if completed.returncode != 0:
                stderr = (completed.stderr or b"").decode("utf-8", "replace").strip()
                raise RenderError(
                    "pdf_conversion_failed",
                    f"LibreOffice вернул код {completed.returncode}: {stderr[-500:]}",
                    retryable=True,
                )

            output_path = os.path.join(outdir, OUTPUT_NAME)
            if not os.path.isfile(output_path):
                candidates = [
                    os.path.join(outdir, name)
                    for name in os.listdir(outdir)
                    if name.lower().endswith(".pdf")
                ]
                if not candidates:
                    stderr = (completed.stderr or b"").decode("utf-8", "replace").strip()
                    raise RenderError(
                        "pdf_output_missing",
                        f"LibreOffice не создал PDF: {stderr[-500:]}",
                        retryable=True,
                    )
                output_path = candidates[0]

            with open(output_path, "rb") as handle:
                data = handle.read()
            if not data:
                raise RenderError("pdf_empty_output", "LibreOffice создал пустой файл")
            if not data.startswith(PDF_MAGIC):
                raise RenderError(
                    "pdf_invalid_output",
                    "выходной файл не начинается с %PDF-",
                )
            return data
        finally:
            shutil.rmtree(workdir, ignore_errors=True)
