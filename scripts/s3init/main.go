// Утилита создания бакетов S3 (MinIO) для dev/CI.
//
// Сервисы создают свои бакеты при старте, но для окружений, где сервис ещё не
// запускался (или бакет удалён), нужен явный шаг. Идемпотентно.
//
//	go run ./scripts/s3init
package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"ocenka/libs/go/s3x"
)

func main() {
	endpoint := os.Getenv("S3_ENDPOINT")
	if endpoint == "" {
		endpoint = "http://127.0.0.1:9100"
	}
	access := os.Getenv("S3_ACCESS_KEY")
	secret := os.Getenv("S3_SECRET_KEY")
	if access == "" || secret == "" {
		fmt.Fprintln(os.Stderr, "S3_ACCESS_KEY and S3_SECRET_KEY are required")
		os.Exit(2)
	}
	buckets := []string{
		envOr("S3_BUCKET_CORE", "ocenka-core"),
		envOr("S3_BUCKET_MARKET_RAW", "ocenka-market-raw"),
		envOr("S3_BUCKET_MARKET_PARQUET", "ocenka-market-parquet"),
		envOr("S3_BUCKET_MARKET_QUARANTINE", "ocenka-market-quarantine"),
		envOr("S3_BUCKET_INTELLIGENCE", "ocenka-intelligence"),
		envOr("S3_BUCKET_REPORT", "ocenka-report"),
	}

	client, err := s3x.New(endpoint, access, secret)
	if err != nil {
		fmt.Fprintln(os.Stderr, "s3 client:", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	failed := 0
	for _, b := range buckets {
		if err := client.EnsureBucket(ctx, b); err != nil {
			fmt.Printf("FAIL %-28s %v\n", b, err)
			failed++
			continue
		}
		fmt.Printf("OK   %s\n", b)
	}
	if failed > 0 {
		os.Exit(1)
	}
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
