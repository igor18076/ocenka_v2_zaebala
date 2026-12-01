# syntax=docker/dockerfile:1
# Образ сервиса valuation. Соответствует SERVICE_CONVENTIONS §10:
# многоступенчатая сборка, статический бинарник, непривилегированный пользователь.
FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY libs ./libs
COPY services/valuation ./services/valuation
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/valuation ./services/valuation/cmd/valuation

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/valuation /app/valuation
USER nonroot:nonroot
EXPOSE 8084
ENTRYPOINT ["/app/valuation"]
CMD ["serve"]
