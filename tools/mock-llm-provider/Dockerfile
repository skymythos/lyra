# syntax=docker/dockerfile:1.7

FROM --platform=$TARGETPLATFORM rust:1.94-alpine AS builder
WORKDIR /src
RUN apk add --no-cache musl-dev

COPY rust-toolchain.toml Cargo.toml Cargo.lock ./
COPY .cargo .cargo
COPY gateway gateway
COPY crates/lyra-engine crates/lyra-engine
COPY tools/mock-llm-provider/Cargo.toml tools/mock-llm-provider/Cargo.toml
COPY tools/mock-llm-provider/src tools/mock-llm-provider/src

RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/target \
    cargo build --locked --release -p mock-llm-provider \
    && cp target/release/mock-llm-provider /out-mock-llm-provider

FROM scratch
COPY --from=builder /out-mock-llm-provider /mock-llm-provider
LABEL org.opencontainers.image.licenses="AGPL-3.0-only"
COPY LICENSE /usr/share/licenses/ai-gateway/LICENSE

EXPOSE 18080
USER 10001:10001
ENTRYPOINT ["/mock-llm-provider"]
