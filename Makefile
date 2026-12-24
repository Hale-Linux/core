# haled, hale-session, hale-firstboot and the hale command.
PREFIX  ?= /usr
DESTDIR ?=
GO      ?= go
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo 0.1)

root     := $(DESTDIR)$(PREFIX)
libexec  := $(root)/libexec/hale
share    := $(root)/share
programs := haled hale-session hale-firstboot
sources  := $(shell find cmd internal -name '*.go' -o -name '*.xml')
flags    := -s -w -X github.com/Hale-Linux/core/internal/version.Version=$(VERSION)

.PHONY: build check install clean

build: $(addprefix build/,$(programs) hale)

build/%: $(sources) go.mod go.sum
	@mkdir -p build
	CGO_ENABLED=0 $(GO) build -trimpath -buildvcs=false -ldflags '$(flags)' -o $@ ./cmd/$*

# The race detector needs a C compiler; everything else does not.
check:
	@test -z "$$(gofmt -l cmd internal)" || { echo "run gofmt on:"; gofmt -l cmd internal; exit 1; }
	$(GO) vet ./...
	@if command -v staticcheck >/dev/null; then echo staticcheck ./...; staticcheck ./...; \
	else echo "staticcheck is not installed, skipping (go install honnef.co/go/tools/cmd/staticcheck@latest)"; fi
	$(GO) test -race ./...

install:
	install -Dm755 -t $(libexec) $(addprefix build/,$(programs))
	install -Dm755 -t $(root)/bin build/hale
	install -Dm644 -t $(root)/lib/systemd/system data/systemd/system/*
	install -Dm644 -t $(root)/lib/systemd/user data/systemd/user/*
	install -Dm644 -t $(root)/lib/tmpfiles.d data/tmpfiles/hale-core.conf
	install -Dm644 -t $(share)/dbus-1/system.d data/dbus/org.halelinux.System1.conf
	install -Dm644 -t $(share)/dbus-1/system-services data/dbus/org.halelinux.System1.service
	install -Dm644 -t $(share)/dbus-1/services data/dbus/org.halelinux.Session1.service
	install -Dm644 -t $(share)/dbus-1/interfaces internal/server/org.halelinux.System1.xml internal/session/org.halelinux.Session1.xml
	install -Dm644 -t $(share)/hale data/share/policy.json data/share/session.json
	install -Dm644 -t $(share)/hale/kwin data/share/kwin/*.js
	install -Dm644 -t $(share)/hale/demo demo/*.json
	install -Dm644 -t $(share)/fish/vendor_completions.d data/fish/hale.fish

clean:
	rm -rf build
