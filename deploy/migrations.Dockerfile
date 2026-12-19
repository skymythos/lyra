FROM postgres:16-alpine
LABEL org.opencontainers.image.licenses="AGPL-3.0-only"
RUN apk add --no-cache python3
COPY LICENSE /usr/share/licenses/ai-gateway/LICENSE
COPY control-plane/migrations /usr/share/ai-gateway/migrations
COPY deploy/migrate.sh /usr/local/bin/ai-gateway-migrate
COPY deploy/migrate-connect.py /usr/local/bin/ai-gateway-migrate-connect.py
RUN chmod -R a+rX /usr/share/ai-gateway /usr/share/licenses/ai-gateway /usr/local/bin/ai-gateway-migrate*
USER 70:70
ENTRYPOINT ["/bin/sh", "/usr/local/bin/ai-gateway-migrate"]
