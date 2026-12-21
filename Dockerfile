# syntax=docker/dockerfile:1
# Four targets: web (Bun on Alpine), hub, agent and cli (Go on distroless).
FROM --platform=$BUILDPLATFORM oven/bun:1.4-alpine AS web-build
WORKDIR /src/web
COPY web/package.json web/bun.lock ./
RUN bun install --frozen-lockfile
COPY web/ ./
RUN bun run build
# A fresh named volume inherits this ownership.
RUN mkdir /data && chown bun:bun /data

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS engine-build
WORKDIR /src/engine
COPY engine/go.mod engine/go.sum ./
RUN go mod download
COPY engine/ ./
ARG TARGETOS TARGETARCH
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath \
    -ldflags "-s -w -X github.com/BioHazard786/warpdock/engine/internal/proto.Version=${VERSION}" \
    -o /out/ ./cmd/warpdock-hub ./cmd/warpdock-agent ./cmd/warpdock

FROM oven/bun:1.4-alpine AS web
WORKDIR /app
COPY web/package.json ./
COPY web/drizzle ./drizzle
COPY --from=web-build /src/web/.output ./.output
COPY --from=web-build --chown=bun:bun /data /data
# bun is uid 1000, same as the hub, so both can write the shared SQLite file.
USER bun
ARG VERSION=dev
ENV NODE_ENV=production \
    PORT=3000 \
    WARPDOCK_BUILD_VERSION=$VERSION \
    WARPDOCK_DB_PATH=/data/warpdock.db \
    MIGRATIONS_DIR=/app/drizzle
VOLUME /data
EXPOSE 3000
HEALTHCHECK --interval=15s --timeout=3s CMD ["bun", "-e", "fetch('http://127.0.0.1:3000/api/healthz').then(r=>process.exit(r.ok?0:1),()=>process.exit(1))"]
CMD ["bun", "run", "start"]

# The hub never touches Docker, so it runs unprivileged.
FROM gcr.io/distroless/static:nonroot AS hub
# The base image's default, /home/nonroot, is unreadable to uid 1000.
WORKDIR /
COPY --from=engine-build /out/warpdock-hub /
USER 1000:1000
ENV WARPDOCK_DB_PATH=/data/warpdock.db WARPDOCK_HUB_PORT=8080
EXPOSE 8080
# No shell or curl in this image, hence the binary's own -healthcheck flag.
HEALTHCHECK --interval=15s --timeout=3s CMD ["/warpdock-hub", "-healthcheck"]
ENTRYPOINT ["/warpdock-hub"]

# The CLI for CI (action.yml) and for running `warpdock mcp` without installing anything.
FROM gcr.io/distroless/static:nonroot AS cli
COPY --from=engine-build /out/warpdock /
ENTRYPOINT ["/warpdock"]

# The agent runs as root: it holds docker.sock (root-equivalent anyway) and writes stack
# directories that Compose and containers own. What it may ask Docker for is policy.yaml's call.
FROM gcr.io/distroless/static AS agent
WORKDIR /
COPY --from=engine-build /out/warpdock-agent /
ENTRYPOINT ["/warpdock-agent"]
