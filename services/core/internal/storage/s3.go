// Package storage — реализация BlobStore поверх S3 (MinIO) через libs/go/s3x.
package storage

import (
	"context"
	"io"

	"ocenka/libs/go/s3x"
)

// S3 — хранилище документов core.
type S3 struct {
	client *s3x.Client
	bucket string
}

// NewS3 создаёт хранилище.
func NewS3(client *s3x.Client, bucket string) *S3 {
	return &S3{client: client, bucket: bucket}
}

// Bucket возвращает имя bucket-а.
func (s *S3) Bucket() string { return s.bucket }

// Put пишет объект потоком, возвращая sha256 и размер.
func (s *S3) Put(ctx context.Context, key string, r io.Reader, contentType string) (string, int64, error) {
	return s.client.PutUnknownSize(ctx, s.bucket, key, r, contentType)
}

// Get открывает объект на чтение.
func (s *S3) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	return s.client.Get(ctx, s.bucket, key)
}

// Remove удаляет объект (например, при отказе от документа).
func (s *S3) Remove(ctx context.Context, key string) error {
	return s.client.Remove(ctx, s.bucket, key)
}

// Stat возвращает размер объекта.
func (s *S3) Stat(ctx context.Context, key string) (int64, error) {
	info, err := s.client.Stat(ctx, s.bucket, key)
	if err != nil {
		return 0, err
	}
	return info.Size, nil
}

// Ready проверяет доступность bucket-а (готовность сервиса).
func (s *S3) Ready(ctx context.Context) error {
	return s.client.EnsureBucket(ctx, s.bucket)
}
