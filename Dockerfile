# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .

ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/ledger-agent \
    ./cmd/server

FROM alpine:3.21

RUN apk add --no-cache ca-certificates tzdata \
    && addgroup -g 10001 -S app \
    && adduser -u 10001 -S -G app -H -s /sbin/nologin app

COPY --from=build /out/ledger-agent /usr/local/bin/ledger-agent

WORKDIR /app
COPY configs/config.yaml configs/config.compose.yaml ./configs/
USER app
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/ledger-agent"]
