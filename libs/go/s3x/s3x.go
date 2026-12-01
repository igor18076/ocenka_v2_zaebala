// Package s3x — S3-совместимое хранилище (MinIO) для файлов и Data Lake.
package s3x

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Client — обёртка над MinIO клиентом.
type Client struct {
	mc *minio.Client
}

// New создаёт клиент. endpoint вида "http://minio:9000".
func New(endpoint, accessKey, secretKey string) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("parse s3 endpoint: %w", err)
	}
	secure := u.Scheme == "https"
	mc, err := minio.New(u.Host, &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: secure,
	})
	if err != nil {
		return nil, fmt.Errorf("s3 client: %w", err)
	}
	return &Client{mc: mc}, nil
}

// EnsureBucket создаёт bucket, если его нет.
func (c *Client) EnsureBucket(ctx context.Context, bucket string) error {
	ok, err := c.mc.BucketExists(ctx, bucket)
	if err != nil {
		return fmt.Errorf("bucket exists %s: %w", bucket, err)
	}
	if ok {
		return nil
	}
	if err := c.mc.MakeBucket(ctx, bucket, minio.MakeBucketOptions{}); err != nil {
		return fmt.Errorf("make bucket %s: %w", bucket, err)
	}
	return nil
}

// Put пишет объект потоком, возвращая sha256 содержимого.
// Размер известен заранее (size) — это позволяет S3-клиенту работать без буферизации.
func (c *Client) Put(ctx context.Context, bucket, key string, r io.Reader, size int64, contentType string) (string, error) {
	h := sha256.New()
	tee := io.TeeReader(r, h)
	info, err := c.mc.PutObject(ctx, bucket, key, tee, size, minio.PutObjectOptions{
		ContentType: contentType,
	})
	if err != nil {
		return "", fmt.Errorf("put %s/%s: %w", bucket, key, err)
	}
	if info.Size != size {
		return "", fmt.Errorf("put %s/%s: size mismatch, wrote %d of %d", bucket, key, info.Size, size)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// PutUnknownSize пишет объект с буферизацией на диск клиента (size=-1).
func (c *Client) PutUnknownSize(ctx context.Context, bucket, key string, r io.Reader, contentType string) (string, int64, error) {
	h := sha256.New()
	tee := io.TeeReader(r, h)
	info, err := c.mc.PutObject(ctx, bucket, key, tee, -1, minio.PutObjectOptions{ContentType: contentType})
	if err != nil {
		return "", 0, fmt.Errorf("put %s/%s: %w", bucket, key, err)
	}
	return hex.EncodeToString(h.Sum(nil)), info.Size, nil
}

// Get открывает объект на чтение.
func (c *Client) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	obj, err := c.mc.GetObject(ctx, bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, fmt.Errorf("get %s/%s: %w", bucket, key, err)
	}
	// Проверяем существование сразу, чтобы ошибка была на вызывающей стороне.
	if _, err := obj.Stat(); err != nil {
		_ = obj.Close()
		return nil, fmt.Errorf("stat %s/%s: %w", bucket, key, err)
	}
	return obj, nil
}

// Stat возвращает метаданные объекта.
func (c *Client) Stat(ctx context.Context, bucket, key string) (minio.ObjectInfo, error) {
	return c.mc.StatObject(ctx, bucket, key, minio.StatObjectOptions{})
}

// PresignGet выдаёт короткоживущую ссылку на скачивание.
func (c *Client) PresignGet(ctx context.Context, bucket, key string, ttl time.Duration) (string, error) {
	u, err := c.mc.PresignedGetObject(ctx, bucket, key, ttl, nil)
	if err != nil {
		return "", fmt.Errorf("presign %s/%s: %w", bucket, key, err)
	}
	return u.String(), nil
}

// Remove удаляет объект.
func (c *Client) Remove(ctx context.Context, bucket, key string) error {
	return c.mc.RemoveObject(ctx, bucket, key, minio.RemoveObjectOptions{})
}

// SanitizeKeyPart убирает опасные символы из части ключа (не доверяем именам файлов).
func SanitizeKeyPart(s string) string {
	repl := func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			return r
		case r == '-', r == '_', r == '.':
			return r
		default:
			return '_'
		}
	}
	out := strings.Map(repl, s)
	out = strings.ReplaceAll(out, "..", "_")
	if len(out) > 120 {
		out = out[len(out)-120:]
	}
	return out
}

// HashReader считает sha256 по мере чтения.
type HashReader struct {
	R io.Reader
	H interface {
		io.Writer
		Sum([]byte) []byte
	}
}

// SHA256Hex возвращает hex-дайджест sha256.
func SHA256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
