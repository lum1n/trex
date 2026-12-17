GHOSTTY_ENV = $(shell scripts/build-ghostty-vt.sh --env | sed -e 's/^export //' -e 's/"//g' -e 's/\$${PKG_CONFIG_PATH:+:\$$PKG_CONFIG_PATH}//')

.PHONY: build test ghostty integration clean deps

build: ghostty
	$(GHOSTTY_ENV) go build -o bin/trex ./cmd/trex

ghostty:
	scripts/build-ghostty-vt.sh

test: ghostty
	$(GHOSTTY_ENV) go test ./...

integration: build
	scripts/integration-test.sh

clean:
	rm -rf bin

# Opt-in: installs the build tools. Never run by build or test.
deps:
	@if command -v brew >/dev/null; then \
		brew install zig pkgconf; \
	else \
		echo "Install Go, zig >= 0.17 and pkgconf (pkg-config) with your package manager."; \
	fi
