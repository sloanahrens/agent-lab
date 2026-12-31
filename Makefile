.PHONY: build test hygiene lint race gate presubmit install clean
build:
	go build ./...
test:
	go test ./... -count=1
# The eval runner is concurrent; run it under the race detector.
race:
	go test -race -count=1 ./internal/eval/runner
# The hygiene scan lists files with git, which the go test cache cannot see,
# so it runs as its own uncached step.
hygiene:
	go test -count=1 ./internal/hygiene
lint:
	go vet ./...
	@test -z "$$(gofmt -l . | tee /dev/stderr)"
gate: lint hygiene test race
presubmit: lint
install:
	go install ./...
clean:
	rm -rf bin
