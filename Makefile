.PHONY: test bench vet examples examples-dev docs docs-build build

test:
	go test -race -timeout=30s -cover ./...

bench:
	go test -run=^$$ -bench=. -benchmem ./reactive/...

vet:
	go vet ./...

examples:
	./scripts/run-examples.sh

examples-dev:
	./scripts/run-examples.sh --dev

docs:
	mkdocs serve

docs-build:
	mkdocs build --strict

build:
	go build -o bin/pulse ./cmd/pulse
	go build -o bin/population ./examples/population
	go build -o bin/task-stream ./examples/task-stream
	go build -o bin/csv-explorer ./examples/csv-explorer
	go build -o bin/incident-console ./examples/incident-console
	go build -o bin/multi-app ./examples/multi-app
	go build -o bin/charts-studio ./examples/charts-studio
