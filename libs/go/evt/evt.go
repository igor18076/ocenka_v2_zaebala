// Package evt — межсервисные события и задания через RabbitMQ.
//
// Гарантии: durable exchange/queues, persistent messages, publisher confirms,
// manual ack, ограниченные повторы с задержкой и DLQ. At-least-once;
// дедупликация в потребителях по message_id (Inbox).
//
// Устойчивость: соединение переподключается с backoff, топология
// переобъявляется, потребители перезапускаются. Без этого после рестарта
// брокера сервисы оставались без очередей и задания «зависали» в queued.
package evt

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"
	amqp "github.com/rabbitmq/amqp091-go"
)

const (
	// EventsExchange — topic exchange доменных событий.
	EventsExchange = "ocenka.events"
	// CommandsExchange — direct exchange команд/заданий.
	CommandsExchange = "ocenka.commands"
	// DLX — dead letter exchange.
	DLX = "ocenka.dlx"

	retryHeader    = "x-retry-count"
	defaultMaxTry  = 5
	defaultRetryMS = 30000
)

// Envelope — конверт сообщения (см. contracts/events/envelope.v1.schema.json).
type Envelope struct {
	SchemaVersion   int             `json:"schema_version"`
	MessageID       string          `json:"message_id"`
	Type            string          `json:"type"`
	OccurredAt      time.Time       `json:"occurred_at"`
	TenantID        string          `json:"tenant_id,omitempty"`
	ActorID         string          `json:"actor_id,omitempty"`
	ProjectID       string          `json:"project_id,omitempty"`
	ProjectRevision int64           `json:"project_revision,omitempty"`
	JobID           string          `json:"job_id,omitempty"`
	CorrelationID   string          `json:"correlation_id,omitempty"`
	CausationID     string          `json:"causation_id,omitempty"`
	IdempotencyKey  string          `json:"idempotency_key,omitempty"`
	Payload         json.RawMessage `json:"payload,omitempty"`
}

// Option настраивает конверт.
type Option func(*Envelope)

// WithTenant задаёт tenant.
func WithTenant(id uuid.UUID) Option {
	return func(e *Envelope) { e.TenantID = id.String() }
}

// WithActor задаёт исполнителя.
func WithActor(id uuid.UUID) Option {
	return func(e *Envelope) { e.ActorID = id.String() }
}

// WithProject задаёт проект и ревизию.
func WithProject(id uuid.UUID, revision int64) Option {
	return func(e *Envelope) {
		e.ProjectID = id.String()
		e.ProjectRevision = revision
	}
}

// WithJob задаёт задание.
func WithJob(id uuid.UUID) Option { return func(e *Envelope) { e.JobID = id.String() } }

// WithCorrelation задаёт correlation/causation/idempotency.
func WithCorrelation(correlation, causation uuid.UUID, idempotencyKey string) Option {
	return func(e *Envelope) {
		if correlation != uuid.Nil {
			e.CorrelationID = correlation.String()
		}
		if causation != uuid.Nil {
			e.CausationID = causation.String()
		}
		e.IdempotencyKey = idempotencyKey
	}
}

// New создаёт конверт с заполненными обязательными полями.
func New(typ string, payload any, opts ...Option) (Envelope, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return Envelope{}, fmt.Errorf("marshal payload: %w", err)
	}
	e := Envelope{
		SchemaVersion: 1,
		MessageID:     uuid.NewString(),
		Type:          typ,
		OccurredAt:    time.Now().UTC(),
		Payload:       raw,
	}
	for _, o := range opts {
		o(&e)
	}
	return e, nil
}

// Validate проверяет обязательные поля.
func (e Envelope) Validate() error {
	if e.SchemaVersion != 1 {
		return fmt.Errorf("unsupported schema_version %d", e.SchemaVersion)
	}
	if e.MessageID == "" || e.Type == "" {
		return fmt.Errorf("message_id and type are required")
	}
	if _, err := uuid.Parse(e.MessageID); err != nil {
		return fmt.Errorf("message_id must be a UUID: %w", err)
	}
	return nil
}

// QueueSpec описывает очередь и её привязки.
type QueueSpec struct {
	Name        string
	Exchange    string
	RoutingKeys []string
}

type consumerSpec struct {
	ctx      context.Context
	queue    string
	name     string
	prefetch int
	maxTries int
	handler  Handler
}

// Conn — соединение с RabbitMQ с автоматическим переподключением.
type Conn struct {
	url string
	log *slog.Logger

	mu        sync.Mutex
	conn      *amqp.Connection
	pub       *amqp.Channel
	specs     []QueueSpec
	consumers []consumerSpec
	closed    bool
	watchOnce sync.Once
}

// Connect открывает соединение и включает режим подтверждений.
func Connect(ctx context.Context, url string, log *slog.Logger) (*Conn, error) {
	if log == nil {
		log = slog.Default()
	}
	c := &Conn{url: url, log: log}
	if err := c.dial(); err != nil {
		return nil, err
	}
	return c, nil
}

// dial открывает соединение и канал публикации. Вызывается под c.mu.
func (c *Conn) dial() error {
	conn, err := amqp.DialConfig(c.url, amqp.Config{
		Heartbeat: 10 * time.Second,
		Locale:    "en_US",
		Dial:      amqp.DefaultDial(15 * time.Second),
	})
	if err != nil {
		return fmt.Errorf("rabbitmq dial: %w", err)
	}
	ch, err := conn.Channel()
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("rabbitmq channel: %w", err)
	}
	if err := ch.Confirm(false); err != nil {
		_ = conn.Close()
		return fmt.Errorf("rabbitmq confirm mode: %w", err)
	}
	c.conn = conn
	c.pub = ch
	c.watchOnce = sync.Once{}
	c.watch()
	return nil
}

// watch запускает супервизор переподключения для текущего соединения.
func (c *Conn) watch() {
	conn := c.conn
	if conn == nil {
		return
	}
	conn.NotifyClose(make(chan *amqp.Error, 1))
	go func() {
		<-connClosed(conn)
		c.mu.Lock()
		closed := c.closed
		current := c.conn == conn
		c.mu.Unlock()
		if closed || !current {
			return
		}
		c.log.Warn("rabbitmq connection closed, reconnecting")
		backoff := time.Second
		for attempt := 1; attempt <= 30; attempt++ {
			c.mu.Lock()
			if c.closed {
				c.mu.Unlock()
				return
			}
			if err := c.dial(); err != nil {
				c.mu.Unlock()
				c.log.Warn("rabbitmq reconnect failed", "attempt", attempt, "error", err)
				time.Sleep(backoff)
				if backoff < 30*time.Second {
					backoff *= 2
				}
				continue
			}
			// Переобъявляем топологию и перезапускаем потребителей.
			if err := c.declareLocked(); err != nil {
				c.log.Error("rabbitmq redeclare failed", "error", err)
			}
			consumers := append([]consumerSpec(nil), c.consumers...)
			c.mu.Unlock()
			c.log.Info("rabbitmq reconnected", "attempt", attempt)
			for _, spec := range consumers {
				c.startConsumer(spec)
			}
			return
		}
	}()
}

// connClosed ждёт закрытия соединения.
func connClosed(conn *amqp.Connection) <-chan *amqp.Error {
	ch := make(chan *amqp.Error, 1)
	conn.NotifyClose(ch)
	return ch
}

// Close закрывает соединение.
func (c *Conn) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.pub != nil {
		_ = c.pub.Close()
	}
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

// Declare объявляет exchanges, очереди, retry-очереди и DLQ.
func (c *Conn) Declare(specs []QueueSpec) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.specs = append([]QueueSpec(nil), specs...)
	return c.declareLocked()
}

// declareLocked объявляет сохранённую топологию. Вызывается под c.mu.
func (c *Conn) declareLocked() error {
	if c.pub == nil {
		return fmt.Errorf("rabbitmq channel is not connected")
	}
	for _, ex := range []struct {
		name string
		kind string
	}{
		{EventsExchange, "topic"},
		{CommandsExchange, "direct"},
		{DLX, "direct"},
	} {
		if err := c.pub.ExchangeDeclare(ex.name, ex.kind, true, false, false, false, nil); err != nil {
			return fmt.Errorf("declare exchange %s: %w", ex.name, err)
		}
	}

	for _, q := range c.specs {
		dlq := q.Name + ".dlq"
		retry := q.Name + ".retry"

		if _, err := c.pub.QueueDeclare(dlq, true, false, false, false, nil); err != nil {
			return fmt.Errorf("declare dlq %s: %w", dlq, err)
		}
		if err := c.pub.QueueBind(dlq, q.Name+".dlq", DLX, false, nil); err != nil {
			return fmt.Errorf("bind dlq %s: %w", dlq, err)
		}

		if _, err := c.pub.QueueDeclare(retry, true, false, false, false, amqp.Table{
			"x-message-ttl":             int64(defaultRetryMS),
			"x-dead-letter-exchange":    "",
			"x-dead-letter-routing-key": q.Name,
		}); err != nil {
			return fmt.Errorf("declare retry queue %s: %w", retry, err)
		}

		if _, err := c.pub.QueueDeclare(q.Name, true, false, false, false, amqp.Table{
			"x-dead-letter-exchange":    DLX,
			"x-dead-letter-routing-key": q.Name + ".dlq",
		}); err != nil {
			return fmt.Errorf("declare queue %s: %w", q.Name, err)
		}
		for _, rk := range q.RoutingKeys {
			if err := c.pub.QueueBind(q.Name, rk, q.Exchange, false, nil); err != nil {
				return fmt.Errorf("bind %s -> %s: %w", q.Name, rk, err)
			}
		}
	}
	return nil
}

// Publish публикует конверт с подтверждением брокера.
// При разрыве соединения делает одну попытку переподключения.
func (c *Conn) Publish(ctx context.Context, exchange, routingKey string, env Envelope) error {
	if err := env.Validate(); err != nil {
		return err
	}
	body, err := json.Marshal(env)
	if err != nil {
		return fmt.Errorf("marshal envelope: %w", err)
	}
	publishing := amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		MessageId:    env.MessageID,
		Type:         env.Type,
		Timestamp:    env.OccurredAt,
		AppId:        "ocenka",
		Headers: amqp.Table{
			"x-tenant-id":  env.TenantID,
			"x-envelope":   env.Type,
			"x-schema-ver": int32(env.SchemaVersion),
		},
		Body: body,
	}

	for attempt := 0; attempt < 2; attempt++ {
		c.mu.Lock()
		if c.pub == nil {
			if derr := c.dial(); derr != nil {
				c.mu.Unlock()
				return fmt.Errorf("publish %s: %w", routingKey, derr)
			}
		}
		conf, perr := c.pub.PublishWithDeferredConfirmWithContext(ctx, exchange, routingKey, true, false, publishing)
		c.mu.Unlock()
		if perr != nil {
			if attempt == 0 {
				time.Sleep(500 * time.Millisecond)
				continue
			}
			return fmt.Errorf("publish %s: %w", routingKey, perr)
		}
		select {
		case <-conf.Done():
			if !conf.Acked() {
				return fmt.Errorf("publish %s not acknowledged by broker", routingKey)
			}
			return nil
		case <-time.After(10 * time.Second):
			return fmt.Errorf("publish %s: confirm timeout", routingKey)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return fmt.Errorf("publish %s: exhausted attempts", routingKey)
}

// Handler обрабатывает сообщение; ошибка включает retry/DLQ.
type Handler func(ctx context.Context, env Envelope, delivery amqp.Delivery) error

// Consume запускает потребителя с manual ack, limited retry и DLQ.
// Спецификация запоминается: после переподключения потребитель запускается снова.
func (c *Conn) Consume(ctx context.Context, queue, consumer string, prefetch int, maxTries int, handler Handler) error {
	spec := consumerSpec{ctx: ctx, queue: queue, name: consumer, prefetch: prefetch, maxTries: maxTries, handler: handler}
	c.mu.Lock()
	c.consumers = append(c.consumers, spec)
	c.mu.Unlock()
	return c.startConsumer(spec)
}

func (c *Conn) startConsumer(spec consumerSpec) error {
	c.mu.Lock()
	conn := c.conn
	c.mu.Unlock()
	if conn == nil {
		return fmt.Errorf("consume %s: no connection", spec.queue)
	}
	ch, err := conn.Channel()
	if err != nil {
		return fmt.Errorf("consumer channel: %w", err)
	}
	prefetch := spec.prefetch
	if prefetch <= 0 {
		prefetch = 8
	}
	if err := ch.Qos(prefetch, 0, false); err != nil {
		_ = ch.Close()
		return err
	}
	deliveries, err := ch.Consume(spec.queue, spec.name, false, false, false, false, nil)
	if err != nil {
		_ = ch.Close()
		return fmt.Errorf("consume %s: %w", spec.queue, err)
	}
	maxTries := spec.maxTries
	if maxTries <= 0 {
		maxTries = defaultMaxTry
	}

	go func() {
		defer func() { _ = ch.Close() }()
		for {
			select {
			case <-spec.ctx.Done():
				return
			case d, ok := <-deliveries:
				if !ok {
					// Канал закрыт (например, рестарт брокера): переподключение
					// и повторный запуск сделает супервизор Conn.
					c.log.Warn("rabbitmq consumer channel closed", "queue", spec.queue)
					return
				}
				env, derr := decode(d.Body)
				if derr != nil {
					c.log.Error("invalid message, dropping to dlq", "queue", spec.queue, "error", derr)
					_ = d.Nack(false, false)
					continue
				}
				hctx, cancel := context.WithTimeout(spec.ctx, 5*time.Minute)
				herr := spec.handler(hctx, env, d)
				cancel()
				if herr == nil {
					if err := d.Ack(false); err != nil {
						c.log.Error("ack failed", "queue", spec.queue, "error", err)
					}
					continue
				}

				tries := headerInt(d.Headers, retryHeader)
				if tries+1 >= maxTries {
					c.log.Error("message failed permanently, to dlq", "queue", spec.queue, "type", env.Type, "error", herr)
					if err := d.Nack(false, false); err != nil {
						c.log.Error("nack failed", "queue", spec.queue, "error", err)
					}
					continue
				}
				c.log.Warn("message failed, scheduling retry", "queue", spec.queue, "type", env.Type,
					"attempt", tries+1, "error", herr)
				if err := ch.PublishWithContext(context.Background(), "", spec.queue+".retry", false, false, amqp.Publishing{
					ContentType:  "application/json",
					DeliveryMode: amqp.Persistent,
					MessageId:    env.MessageID,
					Type:         env.Type,
					Timestamp:    time.Now().UTC(),
					Headers: amqp.Table{
						retryHeader:    int32(tries + 1),
						"x-last-error": truncate(herr.Error(), 500),
					},
					Body: d.Body,
				}); err != nil {
					c.log.Error("retry publish failed", "queue", spec.queue, "error", err)
					_ = d.Nack(false, true)
					continue
				}
				if err := d.Ack(false); err != nil {
					c.log.Error("ack after retry failed", "queue", spec.queue, "error", err)
				}
			}
		}
	}()
	return nil
}

func decode(body []byte) (Envelope, error) {
	var env Envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return Envelope{}, err
	}
	if err := env.Validate(); err != nil {
		return Envelope{}, err
	}
	return env, nil
}

func headerInt(h amqp.Table, key string) int {
	v, ok := h[key]
	if !ok {
		return 0
	}
	switch t := v.(type) {
	case int32:
		return int(t)
	case int64:
		return int(t)
	case int:
		return t
	case string:
		n, _ := strconv.Atoi(t)
		return n
	default:
		return 0
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
