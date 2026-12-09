SHELL := /bin/bash

.PHONY: all host test device deb clean

all: host

host:
	mkdir -p build
	go build -o build/cablenet ./cmd/cablenet

test:
	go test ./...

device:
	./scripts/build_device.sh

deb: device
	./scripts/package_deb.sh

clean:
	rm -rf build
