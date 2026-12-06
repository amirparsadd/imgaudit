# CI recipes

## GitHub Action

```yaml
- uses: amirparsadd/imgaudit@v1
```

`@v1` tracks every 1.x release. Pin an exact release with `@v1.0.0`, or pin the binary independently with `with: { version: v1.0.0 }`.

| Input | Default | |
|---|---|---|
| `path` | `.` | file or directory to scan |
| `fail-on` | config / `error` | `error`, `warn`, `none` |
| `platforms` | config / `linux/amd64,linux/arm64` | required platforms |
| `max-age` | config / `730` | stale threshold in days |
| `ignore` | | comma-separated rule IDs |
| `offline` | `false` | skip registry lookups |
| `config` | | config file path |
| `format` | `github` | `github` adds PR annotations **and** a job summary |
| `output` | | write the report to a file (for `sarif`) |
| `version` | `latest` | which release to download |

The action verifies the SHA-256 of the downloaded archive against the release's `checksums.txt`.

### Private images and Docker Hub rate limits

GitHub-hosted runners share IP addresses, so anonymous Docker Hub requests can be rate limited. Log in first; imgaudit reads the resulting Docker config:

```yaml
- uses: docker/login-action@v3
  with:
    username: ${{ vars.DOCKERHUB_USERNAME }}
    password: ${{ secrets.DOCKERHUB_TOKEN }}
- uses: amirparsadd/imgaudit@v1
```

### Code scanning (SARIF)

```yaml
permissions:
  security-events: write
steps:
  - uses: actions/checkout@v4
  - uses: amirparsadd/imgaudit@v1
    with:
      format: sarif
      output: imgaudit.sarif
      fail-on: none
  - uses: github/codeql-action/upload-sarif@v3
    with:
      sarif_file: imgaudit.sarif
```

### Run it on a schedule

Images rot even when your code doesn't. A weekly run catches a tag that just went end-of-life:

```yaml
on:
  schedule: [{ cron: "0 6 * * 1" }]
```

## Any other CI (GitLab, CircleCI, Jenkins, …)

```bash
curl -fsSL https://github.com/amirparsadd/imgaudit/releases/latest/download/imgaudit_linux_amd64.tar.gz | tar xz
./imgaudit
```

## pre-commit

```yaml
repos:
  - repo: https://github.com/amirparsadd/imgaudit
    rev: v1.0.0
    hooks:
      - id: imgaudit-offline   # instant, no network: flags latest/untagged images
```

The networked `imgaudit` hook is available too, with `stages: [manual]` by default.
