.PHONY: build check test demo

build:
	go build -o bin/relay ./cmd/relay

check:
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...
	go test -race -cover ./...

test:
	go test ./...

demo:
	./examples/script-agents/demo.sh
