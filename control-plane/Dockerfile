# syntax=docker/dockerfile:1
FROM node:24-alpine AS console-build
WORKDIR /console
COPY console/package.json console/package-lock.json ./
COPY console/patches ./patches
COPY console/scripts/verify-tdesign-focus-patch.mjs ./scripts/verify-tdesign-focus-patch.mjs
RUN --mount=type=cache,target=/root/.npm npm ci
COPY console ./
RUN npm run build

FROM golang:1.26.10-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=console-build /console/dist ./console/dist
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server

FROM alpine:3.22
RUN apk add --no-cache ca-certificates tzdata
LABEL org.opencontainers.image.licenses="AGPL-3.0-only"
WORKDIR /app
COPY --from=build /out/server /app/server
COPY LICENSE /app/LICENSE
COPY configs /app/configs
RUN mkdir /app/logs && chown 10001:10001 /app/logs
USER 10001:10001
EXPOSE 18888 18889 18890
ENTRYPOINT ["/app/server"]
CMD ["-conf", "/app/configs"]
