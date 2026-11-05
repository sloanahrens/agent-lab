.PHONY: build test hygiene lint gate presubmit install clean
build:
	go build ./...
test:
	go test ./... -count=1
# The hygiene scan lists files with git, which the go test cache cannot see,
# so it runs as its own uncached step.
hygiene:
	go test -count=1 ./internal/hygiene
lint:
	go vet ./...
	@test -z "$$(gofmt -l . | tee /dev/stderr)"
gate: lint hygiene test
presubmit: lint
install:
	go install ./...
clean:
	rm -rf bin
