# syntax=docker/dockerfile:1.7
FROM golang:1.26-alpine AS builder
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
ARG VERSION=1.5.0
ARG COMMIT=unknown
ARG BUILD_DATE=unknown
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT} -X main.date=${BUILD_DATE}" \
    -o /out/vraxter ./cmd/vraxter

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.title="Vraxter Sovereign Execution Trust Kernel" \
      org.opencontainers.image.source="https://github.com/vraxter/vraxter" \
      org.opencontainers.image.vendor="Vraxter LLC"

COPY --from=builder /out/vraxter /usr/local/bin/vraxter
USER nonroot:nonroot
ENV VRAXTER_HOME=/var/lib/vraxter \
    VRAXTER_PROFILE=production
VOLUME ["/var/lib/vraxter"]
EXPOSE 8443 9090
ENTRYPOINT ["/usr/local/bin/vraxter"]
CMD ["--home", "/var/lib/vraxter", "up", "--profile", "production", "--obs-listen", "0.0.0.0:9090"]
