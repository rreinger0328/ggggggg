FROM golang:1.26-bookworm AS build

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
# CGO off: libheif and tesseract are invoked as subprocesses, not linked.
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/scanner .

FROM debian:12-slim

# libheif-examples provides heif-convert (HEIC/HEIF decode).
# tesseract-ocr-eng covers the BIP39 English word list only.
RUN apt-get update && apt-get install -y --no-install-recommends \
        libheif-examples \
        tesseract-ocr \
        tesseract-ocr-eng \
        ca-certificates \
        tzdata \
    && rm -rf /var/lib/apt/lists/*

COPY --from=build /out/scanner /usr/local/bin/scanner

ENV SCAN_DIR=/pics \
    SCAN_INTERVAL=5m \
    SCAN_CONCURRENCY=4 \
    STATE_PATH=/state/state.json \
    TZ=Asia/Singapore

RUN mkdir -p /pics /state
VOLUME ["/state"]

ENTRYPOINT ["/usr/local/bin/scanner"]
