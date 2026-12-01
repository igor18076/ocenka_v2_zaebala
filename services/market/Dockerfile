# Market Service — Go, непривилегированный runtime-образ.
# Включает cmd/market (serve|migrate|healthcheck|gen|bench|replay).
FROM golang:1.27.4-alpine AS build
WORKDIR /src

# Кеш зависимостей отдельным слоем.
COPY go.mod go.sum ./
RUN go mod download

COPY libs ./libs
COPY services/market ./services/market

# CGO не нужен: clickhouse-go/parquet-go/minio работают в pure-Go режиме.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/market ./services/market/cmd/market \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/market-gen ./services/market/cmd/gen \
 && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o /out/market-bench ./services/market/cmd/bench

FROM gcr.io/distroless/static-debian12:nonroot
WORKDIR /app
COPY --from=build /out/market /app/market
COPY --from=build /out/market-gen /app/market-gen
COPY --from=build /out/market-bench /app/market-bench
# Временные файлы импорта — только внутри контейнера, не в образе.
ENV MARKET_TEMP_DIR=/tmp/market
USER nonroot:nonroot
ENTRYPOINT ["/app/market"]
