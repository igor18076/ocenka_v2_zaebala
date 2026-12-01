# ADR-0005: RabbitMQ + Transactional Outbox, at-least-once и Inbox-дедупликация

**Статус:** принято  
**Дата:** 2026-11-25

**Контекст:** ТЗ §5.1 требует durable exchange/queues, persistent messages,
publisher confirms, manual ack, DLQ, ограниченные повторы, outbox в каждой БД,
публикующей события, и дедупликацию в потребителях. Exactly-once не обещается.

**Решение:**
1. Топология объявляется кодом (`libs/go/evt.Declare`): `ocenka.events` (topic),
   `ocenka.commands` (direct), `ocenka.dlx`. Для каждой очереди `<svc>.commands`
   создаются `<svc>.commands.retry` (TTL 30 s) и `<svc>.commands.dlq`.
2. Публикация: доменное изменение + строка `outbox` в одной транзакции;
   relay (`libs/go/outbox.Relay`) публикует с publisher confirms и помечает
   `published_at`. При сбое между записью и публикацией событие будет
   опубликовано повторно (at-least-once).
3. Потребление: manual ack только после надёжного сохранения результата;
   при ошибке — перепубликация в retry-очередь с `x-retry-count`, после
   `maxTries` — в DLQ. Отмена не удаляет историю.
4. Дедупликация: `inbox(message_id uuid pk, consumer text)` в каждой БД,
   `INSERT ... ON CONFLICT DO NOTHING` в той же транзакции, что и эффект.
5. Бинарные файлы через брокер не передаются — только ключи S3 и checksums.

**Следствия:** сообщения идемпотентны по `message_id`; для внешних эффектов
(LLM-вызовы, рендер) применяются отдельные ключи идемпотентности.
