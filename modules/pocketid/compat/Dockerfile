# syntax=docker/dockerfile:1.7@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e

# This file uses multi-stage builds to build the application from source, including the front-end
# It follows the Dockerfile of upstream Pocket ID v3, whose runtime stage is distroless and rootless, and pins every
# base image by digest through the build arguments the native release adapter passes for its platform

# Tags passed to "go build"
ARG BUILD_TAGS=""

# Stage 1: Build Frontend
ARG FRONTEND_IMAGE
ARG GO_IMAGE
ARG RUNTIME_IMAGE
FROM --platform=$BUILDPLATFORM ${FRONTEND_IMAGE} AS frontend-builder
ENV CI=true
WORKDIR /app

COPY --chown=vp:vp package.json pnpm-workspace.yaml pnpm-lock.yaml .node-version ./
# The workspace manifests the install needs, copied to the exact paths upstream's COPY --parents produced.
# docker/dockerfile:1.7 does not parse --parents, so each one is named and placed explicitly.
COPY --chown=vp:vp frontend/package.json ./frontend/package.json
COPY --chown=vp:vp packages/tests/package.json ./packages/tests/package.json
COPY --chown=vp:vp packages/email-templates/package.json ./packages/email-templates/package.json
COPY --chown=vp:vp packages/ui/package.json ./packages/ui/package.json
RUN --mount=type=cache,id=pocket-id-pnpm,target=/home/vp/.local/share/pnpm/store,sharing=locked,uid=1000,gid=1000 \
  vp -C frontend install --frozen-lockfile --prefer-offline

COPY --chown=vp:vp ./packages/ui ./packages/ui/
COPY --chown=vp:vp ./frontend ./frontend/

RUN --mount=type=cache,target=/app/frontend/node_modules/.vite,uid=1000,gid=1000 \
  --mount=type=cache,target=/app/frontend/.svelte-kit,uid=1000,gid=1000 \
  BUILD_OUTPUT_PATH=dist vp -C frontend run build

# Stage 2: Build Backend
FROM ${GO_IMAGE} AS backend-builder
ARG BUILD_TAGS
WORKDIR /build
COPY ./backend/go.mod ./backend/go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod \
  go mod download

COPY ./backend ./
COPY --from=frontend-builder /app/frontend/dist ./frontend/dist
COPY .version .version

# The runtime needs two writable directories; their empty sources are staged here so the final image
# gets them with an explicit owner instead of depending on how a builder creates a WORKDIR after USER
RUN mkdir -p /build/writable/data /build/writable/cache

WORKDIR /build/cmd
RUN --mount=type=cache,target=/go/pkg/mod \
  --mount=type=cache,target=/root/.cache/go-build \
  VERSION=$(cat /build/.version) && \
  CGO_ENABLED=0 \
  GOOS=linux \
  go build \
    -tags "nomsgpack,${BUILD_TAGS}" \
    -ldflags="-w -s -X github.com/pocket-id/pocket-id/backend/internal/version.Current=${VERSION} -buildid=${VERSION}" \
    -trimpath \
    -o /build/pocket-id \
    .

# Stage 3: Production Image
FROM ${RUNTIME_IMAGE}
ARG SOURCE_SHA
ARG DERIVATIVE_VERSION
ARG UPSTREAM_COMMIT
ARG PATCH_SHA256
LABEL org.opencontainers.image.title="PocketID membership CAS compatibility derivative" \
      org.opencontainers.image.version="${DERIVATIVE_VERSION}" \
      org.opencontainers.image.source="https://github.com/kombifyio/stackKits" \
      org.opencontainers.image.revision="${SOURCE_SHA}" \
      org.opencontainers.image.licenses="BSD-2-Clause" \
      io.kombify.pocketid.upstream="${UPSTREAM_COMMIT}" \
      io.kombify.pocketid.patch="${PATCH_SHA256}"
WORKDIR /app

COPY --from=backend-builder /build/pocket-id /app/pocket-id
COPY --from=backend-builder --chown=65532:65532 /build/writable/data /app/data
COPY --from=backend-builder --chown=65532:65532 /build/writable/cache /app/cache
COPY LICENSE /usr/share/licenses/pocket-id/LICENSE

# The runtime is distroless and rootless: no shell, no su-exec and no entrypoint script.
# /app/data and /app/cache belong to the non-root user the image runs as, so a volume mounted over either keeps that owner.
USER 65532:65532

EXPOSE 1411 1414/udp
ENV APP_ENV=production

HEALTHCHECK --interval=90s --timeout=5s --start-period=10s --retries=3 CMD [ "/app/pocket-id", "healthcheck" ]

ENTRYPOINT ["/app/pocket-id"]
