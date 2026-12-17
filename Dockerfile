FROM golang:1.26 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go i18n.json ./
COPY templates ./templates
COPY static ./static
# sin cgo: binario estático (SQLite es modernc.org/sqlite, Go puro)
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /etiquetas .

FROM debian:trixie-slim
# cups-client aporta `lp` para imprimir contra el CUPS del host (socket
# /run/cups montado); ca-certificates, para SMTP con TLS.
RUN apt-get update \
    && apt-get install -y --no-install-recommends cups-client ca-certificates \
    && rm -rf /var/lib/apt/lists/*
COPY --from=build /etiquetas /usr/local/bin/etiquetas

# Defaults sembrados en el primer arranque (luego se editan desde /admin).
ENV ETIQUETAS_DB=/data/etiquetas.db \
    BASE_URL=http://localhost:8088

EXPOSE 8000
CMD ["etiquetas"]
