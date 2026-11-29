VERSION ?= 0.5.0
IMAGE   ?= ghcr.io/scheff-of-staff/scheff-writer

.PHONY: build test vet check run image release ship clean pii-scan

build:
	go build -trimpath -o bin/scheff-writer ./cmd/scheff-writer

test:
	go test ./...

vet:
	go vet ./...

check: vet test

# Local run against a folder of Markdown projects, no sign-in, plain
# http on localhost only. Example: make run ROOT=~/writing
ROOT ?= ./example
run: build
	mkdir -p $(ROOT)/04_Projects
	WRITER_ROOT=$(ROOT) WRITER_ALLOW_NO_AUTH=1 WRITER_LISTEN=127.0.0.1:8445 ./bin/scheff-writer

# Local single-arch image.
image:
	docker build -t $(IMAGE):$(VERSION) .

# Registry-free deploy: build an image for the server's platform and
# stream it over SSH into the server's Docker. No registry, no tokens.
# HOST is the server's SSH name: pass it (`make ship HOST=myserver`) or
# set it once in the gitignored local.mk (`HOST = myserver`).
PLATFORM ?= linux/amd64
-include local.mk
# Multi-arch image to the registry (needs `docker login ghcr.io`).
# ghcr reads the repo link and description of a multi-arch image from
# its index, so they go there as annotations as well as image labels.
SOURCE_URL ?= $(subst ghcr.io/,https://github.com/,$(IMAGE))
# `make release` pushes; the release workflow's dry run sets it empty.
RELEASE_OUTPUT ?= --push
release:
	docker buildx build --platform linux/amd64,linux/arm64 \
		--annotation "index:org.opencontainers.image.source=$(SOURCE_URL)" \
		--annotation "index:org.opencontainers.image.description=Writing surface that polishes drafts in your own voice" \
		--annotation "index:org.opencontainers.image.licenses=Apache-2.0" \
		-t $(IMAGE):$(VERSION) -t $(IMAGE):latest $(RELEASE_OUTPUT) .

ship:
	@test -n "$(HOST)" || { echo "set HOST: make ship HOST=<server>, or HOST = <server> in local.mk"; exit 2; }
	docker buildx build --platform $(PLATFORM) -t $(IMAGE):$(VERSION) --load .
	docker save $(IMAGE):$(VERSION) | gzip | ssh $(HOST) 'gunzip | docker load'

clean:
	rm -rf bin

# Personal-data scan (patterns in the gitignored .pii-patterns, or
# $PII_PATTERNS in CI). Prints file and line numbers, never the match.
pii-scan:
	python3 scripts/pii_scan.py --summary
