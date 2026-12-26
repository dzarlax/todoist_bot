FROM golang:1.27.5-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /todoist-bot ./cmd/todoist-bot

FROM alpine:3.25
RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /todoist-bot /todoist-bot

USER 65534:65534
EXPOSE 3000
HEALTHCHECK --interval=30s --timeout=5s --start-period=10s \
  CMD wget -q -O /dev/null "http://127.0.0.1:${PORT:-3000}/health" || exit 1
ENTRYPOINT ["/todoist-bot"]
