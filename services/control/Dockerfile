# Control Service (Go). Многоступенчатая сборка, непривилегированный runtime.
FROM golang:1.27.4-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY libs ./libs
COPY services/control ./services/control
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/control ./services/control/cmd/control

FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/control /app/control
USER nonroot:nonroot
EXPOSE 8082
ENTRYPOINT ["/app/control"]
CMD ["serve"]
