.PHONY: test test-web test-engine test-docker lint build up dev-web dev-hub dev-agent

test: test-engine test-web

test-engine:
	cd engine && go vet ./... && go test -race ./...

# Needs a Docker daemon and network (it pulls busybox, hello-world, registry:2); creates and removes
# throwaway containers and a local registry (~20 min).
test-docker:
	cd engine && go test -tags docker -timeout 40m ./...

test-web:
	cd web && bun run test && bunx tsc --noEmit

lint:
	cd web && bunx ultracite check

build:
	docker build --target web -t ghcr.io/biohazard786/warpdock-web:dev .
	docker build --target hub -t ghcr.io/biohazard786/warpdock-hub:dev .
	docker build --target agent -t ghcr.io/biohazard786/warpdock-agent:dev .
	docker build --target cli -t ghcr.io/biohazard786/warpdock-cli:dev .

up: build
	WARPDOCK_VERSION=dev docker compose up -d

dev-web:
	cd web && bun run dev

dev-hub:
	cd engine && set -a && . ../.env && set +a && go run ./cmd/warpdock-hub

# An agent for this machine against the dev hub; set WARPDOCK_AGENT_TOKEN in .env first.
dev-agent:
	cd engine && set -a && . ../.env && set +a && \
	WARPDOCK_HUB_URL=ws://127.0.0.1:$${WARPDOCK_HUB_PORT:-8080}/agent/ws go run ./cmd/warpdock-agent
