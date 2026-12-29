PREFIX ?= $(HOME)/.shizo

ENGINE := $(PREFIX)/engine
GLOBAL := $(PREFIX)/global

SRC := src
DIST := dist
BIN := $(DIST)/shizo

BINARY_NAME := shizo
VERSION     := $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS     := -s -w -X main.version=$(VERSION)

PLATFORMS := linux-amd64 linux-arm64 darwin-amd64 darwin-arm64 windows-amd64

SSG_SRC := cmd/ssg

.PHONY: check build release test complexity mutants install clean site site-serve

build:
	mkdir -p "$(DIST)"
	go build -ldflags="-X main.version=$(VERSION)" -o "$(BIN)" ./src

release: clean
	@echo "Cross-compiling $(BINARY_NAME) $(VERSION)..."
	@$(foreach p,$(PLATFORMS), \
		os=$(word 1,$(subst -, ,$(p))); arch=$(word 2,$(subst -, ,$(p))); \
		out="$(DIST)/$(p)/$(BINARY_NAME)"; \
		[ "$$os" = windows ] && out="$$out.exe"; \
		mkdir -p "$(DIST)/$(p)"; \
		echo "  -> $$out"; \
		( GOOS=$$os GOARCH=$$arch \
			go build -trimpath -ldflags="$(LDFLAGS)" -o "$$out" ./src ) || exit 1; \
	)

# cmd/ssg and the issue-graph helper are modules of their own.
check: complexity
	@out=$$(gofmt -l docs.go src tools cmd .agents/issue-graph); \
		if [ -n "$$out" ]; then echo "not formatted, run gofmt -w on:" >&2; echo "$$out" >&2; exit 1; fi
	go vet ./...
	go -C "$(SSG_SRC)" vet ./...
	go -C .agents/issue-graph/src vet ./...

# -count=1: the focus map test reads the git index, which the test cache ignores.
test:
	go test -count=1 ./...

# Lower the limit when the worst function gets simpler (docs/tooling/CI.md).
complexity:
	go run github.com/uudashr/gocognit/cmd/gocognit@v1.3.0 -over 20 -test=false src tools cmd

mutants:
	@go run ./tools/mutants $(or $(FILES),src/gate src)

install: build
	mkdir -p "$(ENGINE)" "$(GLOBAL)" "$(PREFIX)/logs" "$(PREFIX)/attestations"
	cp "$(BIN)" "$(ENGINE)/shizo"
	cp "$(SRC)/shizo.sh" "$(ENGINE)/shizo.sh"
	chmod 0755 "$(ENGINE)/shizo" "$(ENGINE)/shizo.sh"
	if [ ! -f "$(GLOBAL)/rules" ]; then \
		cp conf/global-rules.starter "$(GLOBAL)/rules"; \
		echo "installed starter rules -> $(GLOBAL)/rules"; \
		SHIZO_DIR="$(PREFIX)" "$(ENGINE)/shizo" attest --global; \
	else \
		echo "kept existing rules  -> $(GLOBAL)/rules"; \
		echo "(re-attest with: shizo attest --global, if you edited them)"; \
	fi
	@if [ -d "$(HOME)/.bash-gate" ]; then \
		echo "NOTE: old install dir ~/.bash-gate found — rename it to ~/.shizo"; \
	fi
	@if [ -d "$(HOME)/.claude-bash-rules" ]; then \
		echo "NOTE: old install dir ~/.claude-bash-rules found — rename it to ~/.shizo"; \
	fi
	@echo "engine installed     -> $(ENGINE)"
	@echo "register the hook (command: $(ENGINE)/shizo.sh) in ~/.claude/settings.json"

site:
	cd "$(SSG_SRC)" && go run . -root ../.. build

site-serve:
	cd "$(SSG_SRC)" && go run . -root ../.. serve

clean:
	if [ -d "$(DIST)" ]; then rm -r "$(DIST)"; fi
	if [ -d "public" ]; then rm -r "public"; fi
