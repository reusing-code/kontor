# Set from engines.bun in frontend/package.json and the go line of
# backend/go.mod (task build / CI)
ARG BUN_VERSION
ARG GO_VERSION
FROM oven/bun:${BUN_VERSION}-alpine AS frontend
WORKDIR /app
COPY frontend/package.json frontend/bun.lock* ./
RUN bun install --frozen-lockfile
COPY frontend/ .
COPY contract-import-spec.txt purchase-import-spec.txt cost-import-spec.txt ../
RUN bun run build

FROM golang:${GO_VERSION}-alpine AS backend
WORKDIR /app
ARG VERSION=unknown
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
COPY backend/go.mod backend/go.sum ./
RUN go mod download
COPY backend/ .
RUN CGO_ENABLED=0 go build \
    -ldflags "-X github.com/reusing-code/kontor/backend/internal/version.Version=${VERSION} -X github.com/reusing-code/kontor/backend/internal/version.Commit=${COMMIT} -X github.com/reusing-code/kontor/backend/internal/version.BuildDate=${BUILD_DATE}" \
    -o server ./cmd/server

FROM alpine:3.24
RUN apk add --no-cache ca-certificates
WORKDIR /app
COPY --from=backend /app/server .
COPY --from=frontend /app/dist ./static
ENV STATIC_DIR=/app/static
ENV DB_PATH=/app/data
ENV LOG_FORMAT=json
ENV ENVIRONMENT=production
EXPOSE 8080
ENTRYPOINT ["./server"]
