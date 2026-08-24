.PHONY: test build run ui-install ui-build sidecar desktop-check desktop-build simulate verify

test:
	go test ./...

build:
	go build ./cmd/lynx-orchestrator

run:
	go run ./cmd/lynx-orchestrator

ui-install:
	cd frontend && npm install

ui-build:
	cd frontend && npm run build

sidecar:
	./scripts/build-sidecar.sh

desktop-check: sidecar ui-build
	cargo check --manifest-path desktop/Cargo.toml

desktop-build: sidecar
	npm --prefix frontend run desktop:build -- --bundles deb

simulate:
	SUPERVISOR_API_TOKEN=$${SUPERVISOR_API_TOKEN:-supervisor-dev-token} ./scripts/simulate-e2e.sh

verify: test build ui-build desktop-check
