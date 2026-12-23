# haled, hale-session, hale-firstboot and the hale command.
PREFIX  ?= /usr
DESTDIR ?=
GO      ?= go

libexec  := $(DESTDIR)$(PREFIX)/libexec/hale
share    := $(DESTDIR)$(PREFIX)/share
units    := $(DESTDIR)$(PREFIX)/lib/systemd
programs := haled hale-session hale-firstboot
sources  := $(shell find cmd internal -name '*.go' -o -name '*.xml')

.PHONY: build check install clean

build: $(addprefix build/,$(programs) hale)

build/%: $(sources) go.mod go.sum
	@mkdir -p build
	CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -ldflags '-s -w' -o $@ ./cmd/$*

# The race detector needs a C compiler; everything else does not.
check:
	@test -z "$$(gofmt -l cmd internal)" || { echo "run gofmt on:"; gofmt -l cmd internal; exit 1; }
	$(GO) vet ./...
	@if command -v staticcheck >/dev/null; then echo staticcheck ./...; staticcheck ./...; \
	else echo "staticcheck is not installed, skipping (go install honnef.co/go/tools/cmd/staticcheck@latest)"; fi
	$(GO) test -race ./...

install:
	install -Dm755 -t $(libexec) $(addprefix build/,$(programs))
	install -Dm755 -t $(DESTDIR)$(PREFIX)/bin build/hale
	install -Dm644 -t $(share)/hale/demo demo/*.json

clean:
	rm -rf build
