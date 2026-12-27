# syntax=docker/dockerfile:1

FROM golang:1.26-alpine AS build

ARG GOPROXY=https://goproxy.cn,direct
ENV GOPROXY=${GOPROXY}

WORKDIR /src

COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download

COPY . .

ARG VERSION=dev
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION}" \
    -o /out/ledger-agent \
    ./cmd/server

FROM alpine:3.21

COPY --from=build /out/ledger-agent /usr/local/bin/ledger-agent

WORKDIR /app
COPY configs/ ./configs/
USER 10001:10001
EXPOSE 8080

ENTRYPOINT ["/usr/local/bin/ledger-agent"]
