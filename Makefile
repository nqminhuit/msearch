GO ?= go
GOFMT ?= gofmt
GO_TAGS := sqlite_fts5
export CGO_ENABLED := 1
.DEFAULT_GOAL := build

find_go = find . \( -name .git -o -name vendor -o -path './.local' -o -path './data' \
	-o -path './downloads' -o -path './bin' -o -path './dist' \) -prune -o -type f -name '*.go'

.PHONY: fmt fmt-check vet test test-race build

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
	$(GO) build -tags $(GO_TAGS) ./...
