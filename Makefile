# Inraid — an Unraid clone
#
# Targets:
#   make            build everything (frontend + binaries)
#   make web        build the Vue SPA into web/dist
#   make inraidd    build the daemon
#   make usb        build the USB creator tool
#   make initrd     build the initrd (bzroot clone)
#   make rootfs     build the rootfs image (needs root)
#   make install    install onto a running Unraid box (TARGET=root@host)
#   make test       run go tests
#   make clean

GOCACHE ?= $(CURDIR)/.gocache
GOPATH ?= $(CURDIR)/.gopath
export GOCACHE GOPATH

VERSION ?= 7.0.0-dev
LDFLAGS := -ldflags "-s -w -X inraid/internal/web.Version=$(VERSION)"

.PHONY: all web inraidd usb initrd rootfs install test vet clean

all: web inraidd usb

web:
	cd web && npm install --cache $(CURDIR)/web/.npm-cache && npm run build
	rm -rf internal/web/dist && mkdir -p internal/web/dist
	cp -r web/dist/* internal/web/dist/

inraidd:
	go build $(LDFLAGS) -o build/inraidd ./cmd/inraidd

usb:
	go build $(LDFLAGS) -o build/inraid-usb ./cmd/inraid-usb

initrd: inraidd
	sh scripts/build-initrd.sh

rootfs: inraidd
	sh scripts/build-rootfs.sh

install: inraidd
	@test -n "$(TARGET)" || (echo "make install TARGET=root@host" && exit 1)
	sh scripts/install-on-unraid.sh $(TARGET)

test:
	go test ./...

vet:
	go vet ./...

clean:
	rm -rf build internal/web/dist web/dist .gocache .gopath