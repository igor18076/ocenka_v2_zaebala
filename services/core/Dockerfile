# Core Service (Application Core / BFF). Build из корня репозитория:
#   docker build -f services/core/Dockerfile .
FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY libs ./libs
COPY services/core ./services/core
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/core ./services/core/cmd/core

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/core /app/core
USER nonroot:nonroot
EXPOSE 8081
ENTRYPOINT ["/app/core"]
CMD ["serve"]
