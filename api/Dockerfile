# syntax=docker/dockerfile:1
# Build context is the repo root (the image also serves site/).

# The compiler runs on the build machine's own CPU and cross-compiles for each
# target; emulating arm64 under QEMU took minutes.
FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH
WORKDIR /src
COPY api/go.mod api/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY api/ ./
# Static binary, no debug info; -trimpath keeps local paths out of the binary.
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags="-s -w" -o /out/api .

# Distroless: no shell or package manager, runs as a non-root user (65532).
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/api /app/api
COPY site/ /app/site/
ENV STATIC_DIR=/app/site PORT=8080 METRICS_PORT=9090
EXPOSE 8080 9090
USER nonroot:nonroot
ENTRYPOINT ["/app/api"]
