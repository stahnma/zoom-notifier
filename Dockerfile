# syntax=docker/dockerfile:1

FROM golang:1.27-bookworm AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=dev
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN CGO_ENABLED=0 go build \
      -ldflags "-X main.version=${VERSION} -X main.commit=${COMMIT} -X main.buildDate=${BUILD_DATE}" \
      -o /out/zoom-notifier ./cmd/zoom-notifier/

FROM litestream/litestream:0.5.19 AS litestream

FROM debian:bookworm-slim
RUN apt-get update \
 && apt-get install -y --no-install-recommends ca-certificates sqlite3 \
 && rm -rf /var/lib/apt/lists/*
COPY --from=litestream /usr/local/bin/litestream /usr/local/bin/litestream
COPY --from=build /out/zoom-notifier /usr/local/bin/zoom-notifier
COPY deploy/litestream.yml /etc/litestream.yml
COPY deploy/entrypoint.sh /usr/local/bin/entrypoint.sh

ENV ZOOMNOTIFIER_HOST=0.0.0.0 \
    ZOOMNOTIFIER_PORT=8080 \
    ZOOMNOTIFIER_DB_PATH=/data/zoom-notifier.db
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
