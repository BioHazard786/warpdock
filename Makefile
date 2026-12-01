.PHONY: test test-web test-engine test-docker lint build up dev-web dev-hub dev-agent

test: test-engine test-web

test-engine:
	cd engine && go vet ./... && go test -race ./...

# Needs a Docker daemon; creates and removes throwaway containers (~3 min).
test-docker:
	cd engine && go test -tags docker ./...

test-web:
	cd web && bun run test && bunx tsc --noEmit

lint:
	cd web && bunx ultracite check

build:
	docker compose build

up:
	docker compose up -d --build

dev-web:
	cd web && bun run dev

dev-hub:
	cd engine && set -a && . ../.env && set +a && go run ./cmd/warpdock-hub

# An agent for this machine against the dev hub; set WARPDOCK_AGENT_TOKEN in .env first.
dev-agent:
	cd engine && set -a && . ../.env && set +a && \
	WARPDOCK_HUB_URL=ws://127.0.0.1:$${WARPDOCK_HUB_PORT:-8080}/agent/ws go run ./cmd/warpdock-agent
