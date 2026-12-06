# imgaudit

**Audit every container image in your repo against the real registry. One line in your workflow.**

```yaml
# .github/workflows/imgaudit.yml
name: imgaudit
on: [pull_request]
jobs:
  imgaudit:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: amirparsadd/imgaudit@v1   # <- the one line
```

That's it. Findings show up as inline annotations on the PR and as a job summary. No config, no Node, no Docker, no setup: the action downloads a single static binary (checksum-verified).

## What it checks

`imgaudit` reads every image reference in your **Dockerfiles**, **Compose files**, **Docker Bake HCL files** and **GitHub workflows** (`container:`, `services:`, `docker://`) and asks the registry:

| Rule | Severity | Catches |
|---|---|---|
| `mutable-tag` | error | `latest`, no tag, `stable`, `edge`, `main`, … with no digest |
| `tag-not-found` | error | the tag or digest doesn't exist (typos, deleted tags) |
| `eol` | error / warn | end-of-life (or within 90 days), via [endoflife.date](https://endoflife.date) |
| `missing-arch` | warn | no `linux/arm64` (or any platform you require) |
| `stale-image` | warn | pinned tag built more than 2 years ago: abandoned upstream? |
| `unverifiable` | info | private image, rate limit, network: reported, never a false failure |

Linters like `dclint` and `hadolint` check *syntax*; Renovate and Dependabot propose *updates*. None of them ask whether the image you pinned actually exists, runs on your CPU, is still maintained, or is past end-of-life.

## Install

| How | Command |
|---|---|
| GitHub Action | `uses: amirparsadd/imgaudit@v1` |
| Binary | download from [Releases](https://github.com/amirparsadd/imgaudit/releases) (linux, macOS, Windows; amd64, arm64) |
| Go | `go install github.com/amirparsadd/imgaudit/cmd/imgaudit@latest` |
| pre-commit | see [docs/ci.md](docs/ci.md#pre-commit) |

## Usage

```console
$ imgaudit
✖ docker-compose.yml:3  [mutable-tag]  No tag given, so this resolves to `latest`. Pin a version.
✖ docker-compose.yml:9  [eol]  postgresql 12 reached end of life on 2024-11-14.
▲ docker-compose.yml:5  [missing-arch]  No linux/arm64 build (available: linux/amd64).

2 error(s), 1 warning(s) · 11 image reference(s)
```

```bash
imgaudit                          # scan the current directory
imgaudit deploy/                  # a directory or a single file
imgaudit --offline                # instant, no network: only mutable tags
imgaudit --format sarif -o imgaudit.sarif   # for GitHub code scanning
imgaudit rules                    # list every rule
```

Suppress a finding in place with a comment on, or directly above, the line:

```yaml
image: postgres:12 # imgaudit-ignore: eol
```

Everything can also live in `.imgaudit.yaml`; see [docs/configuration.md](docs/configuration.md).

Private registries and Docker Hub rate limits: run `docker/login-action` before imgaudit. Credentials from the Docker config are used automatically.

## Docs

- [Rules reference](docs/rules.md)
- [Configuration](docs/configuration.md)
- [CI recipes](docs/ci.md): GitHub Action inputs, SARIF, GitLab, pre-commit
- [Contributing](CONTRIBUTING.md) · [Security policy](SECURITY.md)

## Development

```bash
./scripts/set-owner.sh <your-github-owner>   # once: replaces the amirparsadd placeholder
make bootstrap                               # go mod tidy + git hooks
make test lint
```

Releases are automated: merge Conventional Commits to `main`, then merge the release PR that release-please opens. See [CONTRIBUTING.md](CONTRIBUTING.md).

MIT licensed.
