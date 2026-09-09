# syntax=docker/dockerfile:1
FROM rust:1.94.0-bookworm AS builder

WORKDIR /src

RUN apt-get update \
    && apt-get install --yes --no-install-recommends \
        build-essential \
        clang \
        cmake \
        libssl-dev \
        pkg-config \
    && rm -rf /var/lib/apt/lists/*

COPY . .

RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/target \
    cargo build --locked --release -p ai-gateway --bin tclaw-gateway \
    && install --directory /out \
    && install --mode=0755 target/release/tclaw-gateway /out/tclaw-gateway

FROM debian:bookworm-slim

RUN apt-get update \
    && apt-get install --yes --no-install-recommends ca-certificates curl libstdc++6 \
    && groupadd --system --gid 10001 gateway \
    && useradd --system --uid 10001 --gid gateway --home-dir /nonexistent --shell /usr/sbin/nologin gateway \
    && install --directory --owner=gateway --group=gateway /var/lib/ai-gateway/usage-backfill /var/lib/ai-gateway/usage-outbox \
    && rm -rf /var/lib/apt/lists/*

COPY --from=builder /out/tclaw-gateway /usr/local/bin/tclaw-gateway

ENV ADDR=:8080 \
    METRICS_ADDR=:9090 \
    USAGE_BACKFILL_DIR=/var/lib/ai-gateway/usage-backfill \
    USAGE_OUTBOX_DIR=/var/lib/ai-gateway/usage-outbox

LABEL org.opencontainers.image.licenses="AGPL-3.0-only"
COPY LICENSE /usr/share/licenses/ai-gateway/LICENSE

EXPOSE 8080 9090

USER gateway:gateway

ENTRYPOINT ["/usr/local/bin/tclaw-gateway"]
