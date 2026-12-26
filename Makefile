# Tool versions used by `make lint` and CI.
STATICCHECK := honnef.co/go/tools/cmd/staticcheck@v0.8.2
ERRCHECK    := github.com/kisielk/errcheck@v1.30.0
GOVULNCHECK := golang.org/x/vuln/cmd/govulncheck@v1.10.0
GOCYCLO     := github.com/fzipp/gocyclo/cmd/gocyclo@v0.6.0
# Non-test functions above this cyclomatic complexity fail the lint.
MAX_COMPLEXITY := 15

.PHONY: build check lint test demo sim eval-demo spec-check

build:            ## build bin/relay
	go build -o bin/relay ./cmd/relay

check:            ## format, vet, race tests with coverage
	@test -z "$$(gofmt -l .)" || (gofmt -l . && exit 1)
	go vet ./...
	go test -race -cover ./...

lint:             ## static analysis, unchecked errors, vulnerabilities, complexity budget, doc references
	go run $(STATICCHECK) -checks all ./...
	go run $(ERRCHECK) -ignoretests -exclude .errcheck-excludes ./...
	go run $(GOVULNCHECK) ./...
	go run $(GOCYCLO) -over $(MAX_COMPLEXITY) -ignore _test .
	python3 scripts/check_docs.py

test:
	go test ./...

demo:             ## one relay run with script agents
	./examples/script-agents/demo.sh

sim: build        ## 20 multi-agent factory scenarios against scripted model personas (docs/SIMULATION.md)
	go run ./examples/sim -relay $(CURDIR)/bin/relay

eval-demo:        ## mine tasks, grade relay and chaos scenarios
	./examples/eval-demo/demo.sh

spec-check: build ## validate the Agent Spec export with Oracle's SDK (pip install pyagentspec)
	cd /tmp && rm -f relay.json && $(CURDIR)/bin/relay init >/dev/null
	bin/relay spec -c /tmp/relay.json | python3 scripts/validate_agentspec.py
