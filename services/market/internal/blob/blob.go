// Package blob — S3-хранилище рынка: неизменяемые оригиналы (raw),
// нормализованные Parquet-чанки, quarantine отклонённых строк.
//
// Ключи строятся из scope/source/batch_id, а не из пользовательских имён
// (см. DATA_OWNERSHIP.md): оригиналы immutable, checksum считается при записи.
package blob

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ocenka/libs/go/s3x"
	"ocenka/services/market/internal/domain"
)

// Store — клиент S3 для рынка.
type Store struct {
	c          *s3x.Client
	Raw        string
	Parquet    string
	Quarantine string
	TempDir    string
}

// New создаёт клиент. Bucket-имена обязательны.
func New(endpoint, accessKey, secretKey, rawBucket, parquetBucket, quarantineBucket, tempDir string) (*Store, error) {
	if rawBucket == "" || parquetBucket == "" || quarantineBucket == "" {
		return nil, fmt.Errorf("s3 bucket names must not be empty")
	}
	c, err := s3x.New(endpoint, accessKey, secretKey)
	if err != nil {
		return nil, err
	}
	if tempDir == "" {
		tempDir = filepath.Join(os.TempDir(), "ocenka-market")
	}
	if err := os.MkdirAll(tempDir, 0o700); err != nil {
		return nil, fmt.Errorf("create temp dir %s: %w", tempDir, err)
	}
	return &Store{c: c, Raw: rawBucket, Parquet: parquetBucket, Quarantine: quarantineBucket, TempDir: tempDir}, nil
}

// EnsureBuckets создаёт bucket'ы рынка, если их нет (dev/тесты).
func (s *Store) EnsureBuckets(ctx context.Context) error {
	for _, b := range []string{s.Raw, s.Parquet, s.Quarantine} {
		if err := s.c.EnsureBucket(ctx, b); err != nil {
			return err
		}
	}
	return nil
}

// Ready проверяет доступность S3.
func (s *Store) Ready(ctx context.Context) error {
	if _, err := s.c.Stat(ctx, s.Raw, ".ready-probe"); err != nil {
		// Отсутствие объекта — нормальный ответ, если бакет существует и доступен.
		if isNotFound(err) {
			return nil
		}
		return fmt.Errorf("s3 ready: %w", err)
	}
	return nil
}

func isNotFound(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "not found") || strings.Contains(msg, "nosuchkey") ||
		strings.Contains(msg, "status code: 404") || strings.Contains(msg, "the specified key does not exist")
}

// PutFile загружает локальный файл (размер известен, без буферизации в RAM).
func (s *Store) PutFile(ctx context.Context, bucket, key, path, contentType string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return "", 0, err
	}
	sum, err := s.c.Put(ctx, bucket, key, f, st.Size(), contentType)
	if err != nil {
		return "", 0, err
	}
	return sum, st.Size(), nil
}

// PutStream загружает поток известного размера (например, тело HTTP-запроса,
// уже сохранённое в temp-файл или считанное с Content-Length).
func (s *Store) PutStream(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string) (string, error) {
	return s.c.Put(ctx, bucket, key, r, size, contentType)
}

// Get открывает объект на чтение.
func (s *Store) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	return s.c.Get(ctx, bucket, key)
}

// PresignGet выдаёт короткоживущую ссылку на объект (TTL ≤ 5 минут по
// конвенции; больший TTL отклоняется).
func (s *Store) PresignGet(ctx context.Context, bucket, key string, ttl time.Duration) (string, error) {
	if ttl <= 0 || ttl > 5*time.Minute {
		ttl = 5 * time.Minute
	}
	return s.c.PresignGet(ctx, bucket, key, ttl)
}

// DownloadToTemp скачивает объект во временный файл (для Parquet ReaderAt и
// повторного чтения при resume) и возвращает путь; вызывающий обязан удалить файл.
func (s *Store) DownloadToTemp(ctx context.Context, bucket, key, suffix string) (string, int64, error) {
	rc, err := s.Get(ctx, bucket, key)
	if err != nil {
		return "", 0, err
	}
	defer rc.Close()
	f, err := os.CreateTemp(s.TempDir, "market-*"+suffix)
	if err != nil {
		return "", 0, fmt.Errorf("create temp file: %w", err)
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(f, h), rc)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(f.Name())
		return "", 0, fmt.Errorf("download %s/%s: %w", bucket, key, copyErr)
	}
	if closeErr != nil {
		_ = os.Remove(f.Name())
		return "", 0, closeErr
	}
	_ = h
	return f.Name(), n, nil
}

// PutTempFile загружает временный файл и удаляет его.
func (s *Store) PutTempFile(ctx context.Context, bucket, key, path, contentType string) (string, int64, error) {
	sum, size, err := s.PutFile(ctx, bucket, key, path, contentType)
	_ = os.Remove(path)
	return sum, size, err
}

// RemoveTemp удаляет временный файл.
func RemoveTemp(path string) { _ = os.Remove(path) }

// HashFile считает sha256 файла (для сверки raw).
func HashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

// ScopePath превращает scope_key в безопасный префикс S3.
func ScopePath(scopeKey string) string {
	switch {
	case scopeKey == domain.ScopeKindSystem:
		return "system"
	case strings.HasPrefix(scopeKey, "tenant:"):
		return "tenant/" + s3x.SanitizeKeyPart(strings.TrimPrefix(scopeKey, "tenant:"))
	case strings.HasPrefix(scopeKey, "licensed:"):
		return "licensed/" + s3x.SanitizeKeyPart(strings.TrimPrefix(scopeKey, "licensed:"))
	default:
		return "scope/" + s3x.SanitizeKeyPart(scopeKey)
	}
}

// RawKey — ключ оригинала: scope/source/batch_id/original.ext.
func RawKey(scopeKey, sourceCode, batchID, filename string) string {
	return ScopePath(scopeKey) + "/" + s3x.SanitizeKeyPart(sourceCode) + "/" +
		s3x.SanitizeKeyPart(batchID) + "/original" + SafeExt(filename)
}

// ParquetKey — ключ нормализованного чанка.
func ParquetKey(scopeKey, sourceCode, batchID string, chunk int) string {
	return ScopePath(scopeKey) + "/" + s3x.SanitizeKeyPart(sourceCode) + "/" +
		s3x.SanitizeKeyPart(batchID) + fmt.Sprintf("/chunk-%06d.parquet", chunk)
}

// ManifestKey — ключ манифеста партии (JSON, машиночитаемая сверка).
func ManifestKey(scopeKey, sourceCode, batchID string) string {
	return ScopePath(scopeKey) + "/" + s3x.SanitizeKeyPart(sourceCode) + "/" +
		s3x.SanitizeKeyPart(batchID) + "/manifest.json"
}

// DatasetKey — ключ версионированного ML-датасета.
func DatasetKey(scopeKey, domainName, datasetID string) string {
	return "datasets/" + ScopePath(scopeKey) + "/" + s3x.SanitizeKeyPart(domainName) + "/" +
		s3x.SanitizeKeyPart(datasetID) + "/dataset.parquet"
}

// DatasetManifestKey — ключ манифеста датасета.
func DatasetManifestKey(scopeKey, domainName, datasetID string) string {
	return "datasets/" + ScopePath(scopeKey) + "/" + s3x.SanitizeKeyPart(domainName) + "/" +
		s3x.SanitizeKeyPart(datasetID) + "/manifest.json"
}

// QuarantineKey — ключ файла отклонённых строк партии.
func QuarantineKey(scopeKey, batchID string) string {
	return ScopePath(scopeKey) + "/" + s3x.SanitizeKeyPart(batchID) + "/quarantine.jsonl"
}

// SafeExt возвращает безопасное расширение из имени файла (allowlist).
func SafeExt(filename string) string {
	lower := strings.ToLower(filename)
	for _, ext := range []string{".csv.gz", ".jsonl.gz", ".json.gz", ".parquet", ".csv", ".jsonl",
		".ndjson", ".tsv", ".txt", ".json", ".gz"} {
		if strings.HasSuffix(lower, ext) {
			return ext
		}
	}
	return ".bin"
}

// ContentTypeOf возвращает MIME по расширению (не доверяет имени, только для
// метаданных объекта).
func ContentTypeOf(filename string) string {
	switch SafeExt(filename) {
	case ".csv", ".tsv", ".txt":
		return "text/csv; charset=utf-8"
	case ".jsonl", ".ndjson", ".json":
		return "application/x-ndjson"
	case ".parquet":
		return "application/vnd.apache.parquet"
	case ".gz":
		return "application/gzip"
	default:
		return "application/octet-stream"
	}
}

// ScanReader ограничивает объём чтения (защита от decompression bomb).
func ScanReader(r io.Reader, maxBytes int64) io.Reader {
	return io.LimitReader(r, maxBytes)
}
