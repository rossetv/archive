.PHONY: check test browser build lint fmt hooks

check:
	@test -z "$$(gofmt -l .)" || { echo "gofmt needed:"; gofmt -l .; exit 1; }
	go vet -tags nodynamic,wasm2go ./...
	go vet -tags dev,nodynamic,wasm2go ./...
	golangci-lint run --build-tags nodynamic,wasm2go ./...
	go test -tags nodynamic,wasm2go -p 4 ./...
	@if command -v gitleaks >/dev/null 2>&1; then scripts/hooks/scan; else echo "gitleaks not installed: secret scan skipped"; fi

test:
	go test -tags nodynamic,wasm2go -p 4 ./...

# The stand-in's own tests, then the browser tests (needs Node). Not part of check.
browser:
	go test -tags dev,nodynamic,wasm2go -p 2 ./internal/devtools/standin
	cd test/browser && npm ci && npx playwright install chromium webkit && npx playwright test

build:
	CGO_ENABLED=0 go build -trimpath -tags nodynamic,wasm2go -ldflags="-s -w" -o bin/archive ./cmd/archive

lint:
	golangci-lint run --build-tags nodynamic,wasm2go ./...

fmt:
	gofmt -w .

# Install scripts/hooks/pre-push as the git pre-push hook.
hooks:
	@hook="$$(git rev-parse --git-path hooks/pre-push)"; \
	if [ -e "$$hook" ] || [ -L "$$hook" ]; then echo "$$hook already exists; remove it first"; exit 1; fi; \
	mkdir -p "$$(dirname "$$hook")"; \
	ln -s "$$(pwd)/scripts/hooks/pre-push" "$$hook"; \
	echo "installed $$hook"
