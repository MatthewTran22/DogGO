# Build stage
FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o watchemgo .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o smoketest ./cmd/smoketest
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o stalechecker ./cmd/stalechecker
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o alertworker ./cmd/alertworker
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o ratelimiter ./cmd/ratelimiter

# Runtime stage
FROM alpine:latest

WORKDIR /app

COPY --from=builder /app/watchemgo .
COPY --from=builder /app/smoketest .
COPY --from=builder /app/stalechecker .
COPY --from=builder /app/alertworker .
COPY --from=builder /app/ratelimiter .
COPY --from=builder /app/static ./static

EXPOSE 8080

CMD ["./watchemgo"]
