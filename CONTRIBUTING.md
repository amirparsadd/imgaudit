# Contributing

## Setup

```bash
./scripts/set-owner.sh <your-github-owner>   # first time only, in a fresh fork/template
make bootstrap                               # go mod tidy + install git hooks
```

Requires Go 1.27.4+, [golangci-lint](https://golangci-lint.run) v2 and [lefthook](https://lefthook.dev).

## Everyday commands

| | |
|---|---|
| `make test` | tests with the race detector |
| `make lint` | golangci-lint |
| `make fmt` | gofumpt + goimports |
| `make build` | static binary at `./imgaudit` |
| `make snapshot` | build every release artifact locally |

Git hooks format and lint staged files, check `go.mod` is tidy, run tests before push, and enforce Conventional Commits on the commit message.

## Commits and releases

Use [Conventional Commits](https://www.conventionalcommits.org): `feat:`, `fix:`, `perf:`, `docs:`, `refactor:`, `test:`, `build:`, `ci:`, `chore:`; add `!` or a `BREAKING CHANGE:` footer for breaking changes. PR titles are checked too, because squash-merging uses them as the commit message.

Versioning is [SemVer](https://semver.org), and it is automatic:

1. Merge PRs to `main`.
2. [release-please](https://github.com/googleapis/release-please) keeps a release PR open with the next version and changelog (`feat` → minor, `fix`/`perf` → patch, breaking → major; while on 0.x, breaking → minor).
3. Merge the release PR. CI tags it, GoReleaser builds static binaries for linux/macOS/windows on amd64/arm64 and attaches them with `checksums.txt`, and the moving major tag (`v0`, `v1`, …) is updated so `uses: …@v1` follows along.

To have CI run on release PRs, give release-please a personal access token instead of `GITHUB_TOKEN` (tags and PRs created by `GITHUB_TOKEN` don't trigger workflows).

## Adding an image to EOL coverage

Add the image name to `products` in `internal/eol/eol.go` with its [endoflife.date](https://endoflife.date) product slug, and a case to `internal/eol/eol_test.go`.

## Reporting a false positive

Open an issue with the smallest Dockerfile/Compose/workflow snippet that reproduces it. False positives are bugs.
