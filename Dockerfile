FROM golang:1.23-alpine AS builder

WORKDIR /src
COPY go.mod ./
COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/anvil ./cmd/anvil \
    && CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/anvil-bench ./cmd/anvil-bench

FROM alpine:3.21
RUN apk add --no-cache git ca-certificates \
    && adduser -D -u 10001 anvil
COPY --from=builder /out/anvil /usr/local/bin/anvil
COPY --from=builder /out/anvil-bench /usr/local/bin/anvil-bench
USER anvil
WORKDIR /workspace
ENTRYPOINT ["/usr/local/bin/anvil"]
