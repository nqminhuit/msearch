GO ?= go
GOFMT ?= gofmt
GO_TAGS := sqlite_fts5
export CGO_ENABLED := 1
export WORKSPACE
export LISTEN ?= 127.0.0.1:8080
.DEFAULT_GOAL := build

find_go = find . \( -name .git -o -name vendor -o -path './.local' -o -path './data' \
	-o -path './downloads' -o -path './bin' -o -path './dist' \) -prune -o -type f -name '*.go'

.PHONY: fmt fmt-check vet test test-race build check-workspace crawl-dry-run index serve

fmt:
	$(find_go) -exec $(GOFMT) -w {} +

fmt-check:
	@files="$$( $(find_go) -exec $(GOFMT) -l {} +)" || exit $$?; \
	if [ -n "$$files" ]; then printf 'Run make fmt to format:\n%s\n' "$$files"; exit 1; fi

vet:
	$(GO) vet -tags $(GO_TAGS) ./...

test:
	$(GO) test -tags $(GO_TAGS) ./...

test-race:
	$(GO) test -race -tags $(GO_TAGS) ./...

build:
	mkdir -p ./bin
	$(GO) build -tags $(GO_TAGS) -o ./bin/ ./cmd/hymncrawl ./cmd/hymnindex ./cmd/hymnserve ./cmd/arcingest ./cmd/arcindex

check-workspace:
	@test -n "$$WORKSPACE" && test -d "$$WORKSPACE" || { \
		printf '%s\n' 'Set WORKSPACE to an existing local directory (for example, one created with mktemp -d).' >&2; exit 1; }

crawl-dry-run: check-workspace build
	./bin/hymncrawl -config config/sources.example.json -fixtures testdata/sources/synthetic -state "$$WORKSPACE/state.sqlite"

index: check-workspace build
	./bin/hymnindex -state "$$WORKSPACE/state.sqlite" -out "$$WORKSPACE/search.sqlite"

serve: check-workspace build
	exec ./bin/hymnserve -index "$$WORKSPACE/search.sqlite" -listen "$$LISTEN"
