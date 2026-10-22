# Build stage
FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
ARG GO_BUILD_TAGS=""
RUN CGO_ENABLED=0 GOOS=linux go build -tags="$GO_BUILD_TAGS" -ldflags="-s -w" -o watchemgo .
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o smoketest ./cmd/smoketest
RUN CGO_ENABLED=0 GOOS=linux go build -ldflags="-s -w" -o stalechecker ./cmd/stalechecker
RUN CGO_ENABLED=0 GOOS=linux go build -tags="$GO_BUILD_TAGS" -ldflags="-s -w" -o alertworker ./cmd/alertworker

# Runtime stage
FROM alpine:latest

WORKDIR /app

COPY --from=builder /app/watchemgo .
COPY --from=builder /app/smoketest .
COPY --from=builder /app/stalechecker .
COPY --from=builder /app/alertworker .

EXPOSE 8080

CMD ["./watchemgo"]
