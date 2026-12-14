BIN := mssi
SRC := src

.PHONY: all build test race cover vet fmt install smoke mqtt-test clean

all: build

build:
	go -C $(SRC) build -o ../$(BIN) .

test:
	go -C $(SRC) test ./...

race:
	go -C $(SRC) test -race ./...

cover:
	go -C $(SRC) test -cover ./...

vet:
	go -C $(SRC) vet ./...

# Fail when any file needs gofmt; prints the offenders.
fmt:
	@out="$$(gofmt -l $(SRC))"; \
	if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi

install: build
	install -m 0755 $(BIN) /usr/local/bin/$(BIN)

smoke: build
	python3 $(SRC)/smoke.py

# Opt-in test against a real observer broker (default mqtt.meshcore.ee).
mqtt-test:
	MSSI_TEST_MQTT=1 go -C $(SRC) test -run MQTTIntegration -v ./...

clean:
	rm -f $(BIN)
