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
#   make plg        build the Unraid plugin (.txz + stamped .plg)
#   make plg-deploy push the plugin straight onto a running Unraid box
#   make test       run go tests
#   make clean

GOCACHE ?= $(CURDIR)/.gocache
GOPATH ?= $(CURDIR)/.gopath
export GOCACHE GOPATH

VERSION ?= 7.0.0-dev
LDFLAGS := -ldflags "-s -w -X inraid/internal/web.Version=$(VERSION)"

.PHONY: all web inraidd usb initrd rootfs install plg plg-deploy test vet clean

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

# Unraid plugin (Unraid GUI: Settings -> Plugins). Builds the Slackware
# .txz package plus build/inraid.plg with the package MD5 stamped in.
# PLG_BASE_URL is where inraid.plg and the .txz are hosted for download /
# update checks (defaults to this repo's GitHub releases dir).
PLG_BASE_URL ?=

plg:
	VERSION=$(VERSION) PLG_BASE_URL=$(PLG_BASE_URL) sh scripts/build-plugin.sh

plg-deploy: plg
	@test -n "$(TARGET)" || (echo "make plg-deploy TARGET=root@host" && exit 1)
	VERSION=$(VERSION) sh scripts/deploy-plugin.sh $(TARGET)

test:
	go test ./...

vet:
	go vet ./...

clean:
	rm -rf build internal/web/dist web/dist .gocache .gopath