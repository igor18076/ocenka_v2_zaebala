"""Report Service платформы Ocenka.

Пакет реализует формирование отчётов об оценке: DOCX, PDF, XLSX по
зафиксированному снимку (snapshot), метаданные артефактов, хранение в S3,
идемпотентность и публикацию событий через transactional outbox.

Точка входа ASGI: ``app.main:app``.
"""

__all__ = ["__version__"]

__version__ = "1.0.0"
