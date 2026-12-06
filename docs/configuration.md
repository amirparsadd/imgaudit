# Configuration

imgaudit works with no configuration. To customise it, add `.imgaudit.yaml` (or `.yml`) to the directory you scan, or to the working directory. Unknown keys are an error, so typos don't silently do nothing.

```yaml
# .imgaudit.yaml: every key is optional
platforms: [linux/amd64, linux/arm64]   # platforms every image must support
max-age: 730                            # days; 0 disables stale-image
eol-warn-days: 90
fail-on: error                          # error | warn | none
offline: false

ignore:                                 # rule IDs to skip everywhere
  - stale-image
ignore-images:                          # exact references; a trailing * matches a prefix
  - ghcr.io/amirparsadd/internal-*
exclude:                                # paths to skip: globs or directory prefixes
  - examples
  - docs/**/*.yml
```

## Precedence

Command-line flags beat the config file, which beats the built-in defaults. For lists (`ignore`, `ignore-images`, `exclude`) the config file and the flags are combined.

## Flags

| Flag | Default | Meaning |
|---|---|---|
| `--offline` | off | skip registry and EOL lookups |
| `--platforms` | `linux/amd64,linux/arm64` | required platforms |
| `--max-age` | `730` | stale threshold in days (`0` disables) |
| `--eol-warn-days` | `90` | warn this many days before EOL |
| `--format`, `-f` | `text` | `text`, `json`, `github`, `markdown`, `sarif` |
| `--output`, `-o` | stdout | write the report to a file |
| `--fail-on` | `error` | exit 1 on `error`, `warn`, or never (`none`) |
| `--ignore` | | rule IDs to skip |
| `--ignore-image` | | image references to skip |
| `--exclude` | | paths to skip |
| `--config` | | explicit config file |

Exit codes: `0` clean (or below `--fail-on`), `1` findings at or above `--fail-on`, `2` usage or runtime error.

## What gets scanned

| File | References read |
|---|---|
| `Dockerfile`, `Dockerfile.*`, `*.Dockerfile`, `Containerfile` | `FROM` (skips stage aliases and `scratch`; resolves `ARG` defaults) |
| `compose.yaml`, `docker-compose*.yml`, `compose.*.yml` | every `image:` |
| `.github/workflows/*.yml` | `container:`, `services.*.image`, `uses: docker://…` |
| `docker-bake.hcl`, `*.hcl` | `variable` defaults, `locals`, and `target.args` entries whose key ends in `_IMAGE`, `_REF`, or `_DIGEST` (or is `IMAGE`/`REF`) |

`${VAR:-default}` is resolved with its default. A reference that depends on an unset variable is skipped and counted in the summary (`N skipped`), never guessed. `node_modules`, `.git`, `vendor`, `dist`, `build`, `.next`, `.venv` and `target` are always skipped.
