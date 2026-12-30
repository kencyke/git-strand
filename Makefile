# golangci-lint comes from the devcontainer; its version is set in
# .devcontainer/devcontainer.json and, for CI, in .github/workflows/ci.yml.
GOVULNCHECK_VERSION := v1.11.0
ACTIONLINT_VERSION := v1.7.12
# Keep in step with the goreleaser version in .github/workflows/ci.yml.
GORELEASER_VERSION := v2.20.7
# The default builds goreleaser from source, which Go checks against the public
# checksum database; the release workflow relies on that. The snapshot job in CI
# installs a goreleaser binary instead and passes GORELEASER=goreleaser.
GORELEASER ?= go run github.com/goreleaser/goreleaser/v2@$(GORELEASER_VERSION)

# VERSION stamps the binary, e.g. `make build VERSION=v1.2.3`. Without it the
# binary reports the version Go derives from the module or the checkout.
VERSION ?=
LDFLAGS := $(if $(VERSION),-ldflags "-X github.com/kencyke/git-strand/internal/buildinfo.version=$(VERSION)")

.PHONY: build test lint actionlint notices fmt vuln check assets snapshot snapshot-test release clean

build:
	go build $(LDFLAGS) -o build/bin/git-strand .

test:
	go test -race ./...

lint: actionlint
	golangci-lint run
	go mod tidy -diff
	scripts/third-party-notices.sh | diff - THIRD_PARTY_NOTICES

# Writes THIRD_PARTY_NOTICES, the licenses of what is linked into the binary,
# anew. It is due when a module that go.mod requires changes, and "make lint"
# fails until then.
notices:
	scripts/third-party-notices.sh > THIRD_PARTY_NOTICES

# Checks the workflows: their syntax, and that what an expression names is
# there, as the output of a job that another one reads. The release workflow
# runs only when a tag is pushed, which is late to find a mistake in it.
# Where shellcheck is installed, as in CI, it also checks their scripts.
actionlint:
	go run github.com/rhysd/actionlint/cmd/actionlint@$(ACTIONLINT_VERSION)

fmt:
	golangci-lint fmt

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

check: lint test vuln

# The files that ship next to the binary in a release archive. They are
# printed by the binary, so they always describe the commands it has.
assets: build
	mkdir -p build/man/man1 build/completions
	build/bin/git-strand man > build/man/man1/git-strand.1
	build/bin/git-strand completion bash > build/completions/git-strand.bash
	build/bin/git-strand completion zsh > build/completions/git-strand.zsh
	build/bin/git-strand completion fish > build/completions/git-strand.fish

# Builds the release archives into dist/ without publishing anything.
snapshot:
	$(GORELEASER) release --snapshot --clean

# Checks the archive from `make snapshot` and installs from it with scripts/install.sh.
snapshot-test:
	scripts/test-install.sh dist

# Creates a draft GitHub release for the tag that is checked out, with the
# archives. Only .github/workflows/release.yml runs this: it attests the
# archives and then publishes the draft, and a release made anywhere else
# would have no attestation.
release:
	@test "$$GITHUB_ACTIONS" = true || { echo "make release is for .github/workflows/release.yml: push a tag to release" >&2; exit 1; }
	$(GORELEASER) release --clean

clean:
	rm -rf build dist
