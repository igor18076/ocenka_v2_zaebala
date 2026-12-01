// Package chstore — доступ к ClickHouse: миграции, запись staging/истории,
// публикация, поиск, аналитика, агрегаты, реестр идентичностей и экспорт.
//
// ClickHouse принадлежит только Market Service. Другие сервисы получают данные
// через internal API и события, а не прямым подключением.
package chstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/ClickHouse/clickhouse-go/v2/lib/driver"

	"ocenka/services/market/migrations"
)

// Options — параметры подключения.
type Options struct {
	Addrs        []string
	Database     string
	User         string
	Password     string
	QueryTimeout time.Duration
	MaxOpenConns int
}

// Store — обёртка над соединением ClickHouse.
type Store struct {
	conn driver.Conn
	opts Options
	log  *slog.Logger
}

// Open открывает соединение.
func Open(opts Options, log *slog.Logger) (*Store, error) {
	if len(opts.Addrs) == 0 {
		return nil, fmt.Errorf("clickhouse: no addresses configured")
	}
	if opts.Database == "" {
		opts.Database = "market"
	}
	if opts.QueryTimeout <= 0 {
		opts.QueryTimeout = 30 * time.Second
	}
	if opts.MaxOpenConns <= 0 {
		opts.MaxOpenConns = 16
	}
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: opts.Addrs,
		Auth: clickhouse.Auth{
			Database: opts.Database,
			Username: opts.User,
			Password: opts.Password,
		},
		DialTimeout:     10 * time.Second,
		MaxOpenConns:    opts.MaxOpenConns,
		MaxIdleConns:    opts.MaxOpenConns,
		ConnMaxLifetime: time.Hour,
		Settings: clickhouse.Settings{
			"max_execution_time": math.Max(opts.QueryTimeout.Seconds(), 120),
			"log_queries":        1,
			// Разрешает FINAL отсекать партиции по фильтру. Безопасно: один
			// observation_id всегда попадает в одну партицию (observed_at входит
			// в его хеш), поэтому дедупликация через границы партиций не нужна.
			// Эффект измерен: 16–19× меньше чтения при партиционировании по региону
			// (docs/performance/MARKET_BENCHMARK.md §12).
			"do_not_merge_across_partitions_select_final": 1,
			// Партиционирование по региону×месяцу даёт много партиций на партию:
			// поднимаем лимит, иначе INSERT падает на больших наборах регионов.
			"max_partitions_per_insert_block": 1000,
			// Дедупликация передаёт ids одним параметром-массивом (быстро у клиента),
			// но ClickHouse вставляет его литералом в текст запроса — лимит размера
			// поднят, иначе 20 тыс. ids упираются в 262144 байта.
			"max_query_size": 64 << 20,
			// Группировка по районам на десятках миллионов строк упирается в память:
			// сбрасываем агрегацию на диск после 2 ГиБ вместо OOM.
			"max_bytes_before_external_group_by": 2 << 30,
			"max_bytes_before_external_sort":     2 << 30,
			// Поиск аналогов по истории с FINAL на 10M+ строках упирается в лимит
			// памяти по умолчанию. Лимит поднят осознанно: хост 16 GiB, ClickHouse
			// использует ~3 GiB в покое; значение можно понизить через env в
			// MARKET_CH_MAX_MEMORY_BYTES (см. README сервиса).
			"max_memory_usage": 13 << 30,
		},
		Compression: &clickhouse.Compression{Method: clickhouse.CompressionLZ4},
	})
	if err != nil {
		return nil, fmt.Errorf("clickhouse open: %w", err)
	}
	return &Store{conn: conn, opts: opts, log: log}, nil
}

// Close закрывает соединение.
func (s *Store) Close() error {
	if s == nil || s.conn == nil {
		return nil
	}
	return s.conn.Close()
}

// Ready проверяет готовность ClickHouse.
func (s *Store) Ready(ctx context.Context) error {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return s.conn.Ping(cctx)
}

// connFor возвращает соединение (для тестов подменяется).
func (s *Store) connFor() driver.Conn { return s.conn }

// Migrate применяет DDL-миграции пользователем-мигратором.
//
// Каждая миграция — набор SQL-инструкций, разделённых «;» (разделитель
// учитывает строковые литералы и комментарии). Учёт применённых версий и
// checksum хранится в market.schema_migrations: изменение уже применённой
// миграции — ошибка, а не молчаливое расхождение схемы.
func Migrate(ctx context.Context, opts Options, log *slog.Logger) ([]string, error) {
	conn, err := clickhouse.Open(&clickhouse.Options{
		Addr: opts.Addrs,
		Auth: clickhouse.Auth{
			// Подключаемся к служебной БД: целевая БД market может ещё не
			// существовать на чистом окружении.
			Username: opts.User,
			Password: opts.Password,
		},
		DialTimeout:     10 * time.Second,
		MaxOpenConns:    2,
		ConnMaxLifetime: time.Hour,
	})
	if err != nil {
		return nil, fmt.Errorf("clickhouse migrate connect: %w", err)
	}
	defer func() { _ = conn.Close() }()

	if err := conn.Ping(ctx); err != nil {
		return nil, fmt.Errorf("clickhouse ping as migrator: %w", err)
	}
	db := opts.Database
	if db == "" {
		db = "market"
	}
	if !validIdentifier(db) {
		return nil, fmt.Errorf("invalid clickhouse database name %q", db)
	}
	if err := conn.Exec(ctx, "CREATE DATABASE IF NOT EXISTS "+db); err != nil {
		return nil, fmt.Errorf("create database %s: %w", db, err)
	}
	if err := conn.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS `+db+`.schema_migrations (
			version     String,
			checksum    String,
			applied_at  DateTime64(3, 'UTC') DEFAULT now64(3)
		) ENGINE = MergeTree ORDER BY version`); err != nil {
		return nil, fmt.Errorf("create schema_migrations: %w", err)
	}

	applied := map[string]string{}
	rows, err := conn.Query(ctx, `SELECT version, checksum FROM `+db+`.schema_migrations`)
	if err != nil {
		return nil, fmt.Errorf("load applied clickhouse migrations: %w", err)
	}
	for rows.Next() {
		var v, c string
		if err := rows.Scan(&v, &c); err != nil {
			rows.Close()
			return nil, err
		}
		applied[v] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	entries, err := fs.ReadDir(migrations.ClickHouse, migrations.ClickHouseDir)
	if err != nil {
		return nil, fmt.Errorf("read clickhouse migrations: %w", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".sql") {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)

	var done []string
	for _, name := range names {
		body, err := fs.ReadFile(migrations.ClickHouse, migrations.ClickHouseDir+"/"+name)
		if err != nil {
			return nil, fmt.Errorf("read migration %s: %w", name, err)
		}
		sum := sha256.Sum256(body)
		checksum := hex.EncodeToString(sum[:])
		version := strings.TrimSuffix(name, ".sql")
		if prev, ok := applied[version]; ok {
			if prev != checksum {
				return nil, fmt.Errorf("clickhouse migration %s changed after apply (checksum mismatch)", version)
			}
			continue
		}
		for _, stmt := range splitStatements(string(body)) {
			if strings.TrimSpace(stmt) == "" {
				continue
			}
			// DDL написан с префиксом market.; для тестовой/альтернативной БД
			// префикс заменяется на фактическую БД подключения.
			if db != "market" {
				stmt = strings.ReplaceAll(stmt, "market.", db+".")
			}
			if err := conn.Exec(ctx, stmt); err != nil {
				return nil, fmt.Errorf("apply clickhouse migration %s: %w", version, err)
			}
		}
		if err := conn.Exec(ctx,
			`INSERT INTO `+db+`.schema_migrations (version, checksum) VALUES (?, ?)`, version, checksum); err != nil {
			return nil, fmt.Errorf("record clickhouse migration %s: %w", version, err)
		}
		done = append(done, version)
	}
	if log != nil {
		log.Info("clickhouse migrations applied", "count", len(done), "versions", done)
	}
	return done, nil
}

// splitStatements делит SQL на инструкции по «;», игнорируя «;» внутри
// строковых литералов и комментариев. DDL контролируется репозиторием, поэтому
// полноценный парсер не нужен, но строки учитывать обязательно.
func splitStatements(sql string) []string {
	var out []string
	var b strings.Builder
	inSingle, inDouble, inBacktick := false, false, false
	inLineComment, inBlockComment := false, false
	runes := []rune(sql)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		next := rune(0)
		if i+1 < len(runes) {
			next = runes[i+1]
		}
		switch {
		case inLineComment:
			b.WriteRune(c)
			if c == '\n' {
				inLineComment = false
			}
		case inBlockComment:
			b.WriteRune(c)
			if c == '*' && next == '/' {
				b.WriteRune(next)
				i++
				inBlockComment = false
			}
		case inSingle:
			b.WriteRune(c)
			if c == '\\' && i+1 < len(runes) {
				b.WriteRune(runes[i+1])
				i++
			} else if c == '\'' {
				inSingle = false
			}
		case inDouble:
			b.WriteRune(c)
			if c == '"' {
				inDouble = false
			}
		case inBacktick:
			b.WriteRune(c)
			if c == '`' {
				inBacktick = false
			}
		default:
			switch c {
			case '-':
				if next == '-' {
					inLineComment = true
					b.WriteRune(c)
				} else {
					b.WriteRune(c)
				}
			case '/':
				if next == '*' {
					inBlockComment = true
					b.WriteRune(c)
				} else {
					b.WriteRune(c)
				}
			case '\'':
				inSingle = true
				b.WriteRune(c)
			case '"':
				inDouble = true
				b.WriteRune(c)
			case '`':
				inBacktick = true
				b.WriteRune(c)
			case ';':
				out = append(out, b.String())
				b.Reset()
			default:
				b.WriteRune(c)
			}
		}
	}
	if strings.TrimSpace(b.String()) != "" {
		out = append(out, b.String())
	}
	return out
}

// ErrNoRows — нет результата.
var ErrNoRows = errors.New("no rows")

// validIdentifier проверяет имя БД/таблицы, подставляемое в DDL без параметров.
func validIdentifier(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}
