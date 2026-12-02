.PHONY: build check test demo eval-demo spec-check

build:            ## build bin/relay
	go build -o bin/relay ./cmd/relay

check:            ## format, vet, race tests with coverage
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...
	go test -race -cover ./...

test:
	go test ./...

demo:             ## one relay run with script agents
	./examples/script-agents/demo.sh

eval-demo:        ## mine tasks, grade relay and chaos scenarios
	./examples/eval-demo/demo.sh

spec-check: build ## validate the Agent Spec export with Oracle's SDK (pip install pyagentspec)
	cd /tmp && rm -f relay.json && $(CURDIR)/bin/relay init >/dev/null
	bin/relay spec -c /tmp/relay.json | python3 scripts/validate_agentspec.py
