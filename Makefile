VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)

.PHONY: build test vuln notices install dist clean

build:
	go build -ldflags "-X main.version=$(VERSION)" -o rintel ./cmd/rintel

install:
	go install -ldflags "-X main.version=$(VERSION)" ./cmd/rintel

test:
	go vet ./...
	go test ./...

vuln: # dependency policy: this must print "No vulnerabilities found."
	govulncheck ./...

# The licence texts of every module compiled into the binary on any supported system (the set differs per system); MIT and BSD ask for them wherever a binary is shipped.
# Run after changing a dependency. CI fails when the file is out of date.
notices:
	@{ echo "rintel is built with the Go modules below. Their licence texts follow, as those licences require."; \
	  echo "The bundled TypeScript compiler is covered in NOTICE."; \
	  for os in darwin linux windows; do \
	    GOOS=$$os go list -deps -f '{{with .Module}}{{if .Version}}{{.Path}} {{.Version}} {{.Dir}}{{end}}{{end}}' ./cmd/rintel; \
	  done | sort -u | \
	  while read path version dir; do \
	    for f in $$(ls "$$dir" | grep -iE '^(LICEN[SC]E|COPYING|NOTICE)' | sort); do \
	      printf '\n%s\n%s %s: %s\n%s\n\n' "================================================================================" "$$path" "$$version" "$$f" "================================================================================"; \
	      cat "$$dir/$$f"; \
	    done; \
	  done; } > THIRD_PARTY_NOTICES

# Release archives for every supported system, with their SHA-256 sums. The SQLite driver is pure Go, so each is a plain cross build.
PLATFORMS := darwin/amd64 darwin/arm64 linux/amd64 linux/arm64 windows/amd64 windows/arm64
dist:
	rm -rf dist && mkdir -p dist
	@for p in $(PLATFORMS); do \
	  os=$${p%/*}; arch=$${p#*/}; name=rintel_$${os}_$${arch}; exe=rintel; [ $$os = windows ] && exe=rintel.exe; \
	  mkdir -p dist/$$name && \
	  CGO_ENABLED=0 GOOS=$$os GOARCH=$$arch go build -trimpath -ldflags "-s -w -X main.version=$(VERSION)" -o dist/$$name/$$exe ./cmd/rintel && \
	  cp LICENSE NOTICE THIRD_PARTY_NOTICES README.md dist/$$name/ && \
	  if [ $$os = windows ]; then (cd dist && zip -qr $$name.zip $$name); else (cd dist && COPYFILE_DISABLE=1 tar -czf $$name.tar.gz $$name); fi && \
	  rm -rf dist/$$name && echo dist/$$name || exit 1; \
	done
	cd dist && (command -v sha256sum >/dev/null && sha256sum rintel_* || shasum -a 256 rintel_*) > checksums.txt

clean:
	rm -rf rintel dist
