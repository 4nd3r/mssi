BIN := mssi
SRC := src

COMMIT ?= $(shell \
	c=$$(git rev-parse --short HEAD 2>/dev/null || echo unknown); \
	if [ "$$c" != unknown ] && [ -n "$$(git status --porcelain 2>/dev/null)" ]; then \
		c="$$c+dirty"; \
	fi; \
	echo "$$c")
LDFLAGS := -X main.buildCommit=$(COMMIT)

# Pure Go builds: no C library dependency.
CGO_ENABLED := 0
export CGO_ENABLED

.PHONY: all build test race cover vet fmt install smoke clean

all: build

build:
	go -C $(SRC) build -ldflags "$(LDFLAGS)" -o ../$(BIN) .

test:
	go -C $(SRC) test ./...

race:
	CGO_ENABLED=1 go -C $(SRC) test -race ./...

cover:
	go -C $(SRC) test -cover ./...

vet:
	go -C $(SRC) vet -tags smoke ./...

# Fail when any file needs gofmt; prints the offenders.
fmt:
	@out="$$(gofmt -l $(SRC))"; \
	if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

install: build
	install -m 0755 $(BIN) /usr/local/bin/$(BIN)

smoke: build
	go -C $(SRC) test -tags smoke -run TestSmoke -v .

clean:
	rm -f $(BIN)
