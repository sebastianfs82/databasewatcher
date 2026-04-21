# ── build stage ──────────────────────────────────────────────────────────────
FROM golang:1.25-alpine AS builder

WORKDIR /app

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" \
    -o databasewatcher ./cmd/databasewatcher

# ── runtime stage ─────────────────────────────────────────────────────────────
FROM alpine:3.20

# ca-certificates is required for HTTPS calls to the Databasement API.
RUN apk --no-cache add ca-certificates

WORKDIR /app
COPY --from=builder /app/databasewatcher .

# Run as non-root; note that access to the Docker socket is controlled by the
# supplemental group mapping in the compose file (or a --group-add entry).
USER nobody

ENTRYPOINT ["/app/databasewatcher"]
