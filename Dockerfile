FROM golang:1.26-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -o /out/server ./cmd/server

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
