# Build stage
FROM node:20-alpine AS web-builder
WORKDIR /app
RUN corepack enable pnpm

COPY package.json pnpm-workspace.yaml pnpm-lock.yaml ./
COPY contracts/package.json contracts/
COPY web/package.json web/
RUN pnpm install --frozen-lockfile

COPY contracts/ contracts/
COPY web/ web/
RUN pnpm --filter web build

# Go build stage
FROM golang:1.25.12-alpine AS go-builder
WORKDIR /app

RUN apk add --no-cache git

COPY go.mod go.sum ./
RUN go mod download

COPY . .
COPY --from=web-builder /app/web/dist ./internal/web/static/

ARG VERSION=dev
ARG COMMIT=unknown

RUN CGO_ENABLED=0 go build \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /continua ./cmd/continua

# Runtime stage
FROM alpine:3.19
RUN apk add --no-cache ca-certificates tzdata

# A container is reached on its network interface, so the server binds every
# interface. On a non-loopback bind the server refuses to start without
# CONTINUA_AUTH_TOKEN: pass it with `docker run -e CONTINUA_AUTH_TOKEN=<token>`.
ENV HOST=0.0.0.0

# Without DATABASE_URL the server stores its data in /data/continua.db. Mount a
# volume there to keep it: `docker run -v continua-data:/data ...`.
ENV CONTINUA_HOME=/data
VOLUME /data

COPY --from=go-builder /continua /usr/local/bin/continua

EXPOSE 8080

CMD ["continua", "serve"]
