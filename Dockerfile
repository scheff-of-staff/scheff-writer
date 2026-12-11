# syntax=docker/dockerfile:1
# Multi-stage: static binary on distroless, non-root. Configuration is
# environment-only at run time; nothing secret is baked in.

FROM --platform=$BUILDPLATFORM golang:1.26.12-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/scheff-writer ./cmd/scheff-writer

FROM gcr.io/distroless/static-debian12:nonroot
LABEL org.opencontainers.image.source="https://github.com/scheff-of-staff/scheff-writer" \
      org.opencontainers.image.description="Writing surface that polishes drafts in your own voice" \
      org.opencontainers.image.licenses="Apache-2.0"
COPY --from=build /out/scheff-writer /scheff-writer
ENV WRITER_LISTEN=:8445
EXPOSE 8445
USER nonroot:nonroot
ENTRYPOINT ["/scheff-writer"]
