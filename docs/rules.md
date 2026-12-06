# Rules

Run `imgaudit rules` for the same list in your terminal. Disable a rule with `--ignore <id>`, `ignore:` in `.imgaudit.yaml`, or an inline `# imgaudit-ignore: <id>` comment.

## `mutable-tag` (error)

The tag can change under you: `latest`, no tag at all, `stable`, `edge`, `main`, `master`, `nightly`, `rolling`, `dev`, `canary`, `next`. An image pinned by digest (`image@sha256:…`) is always fine. Works offline.

**Fix:** pin a version (`postgres:16.4`) or a digest.

## `tag-not-found` (error)

The registry answered 404 for that tag or digest: a typo, or a tag that was deleted.

## `missing-arch` (warn)

The image's manifest list has no build for a required platform. Default: `linux/amd64` and `linux/arm64`. Change with `--platforms linux/amd64`. Attestation manifests (`unknown/unknown`) are ignored. Variants count (`linux/arm64/v8` satisfies `linux/arm64`).

## `stale-image` (warn)

The pinned image was built more than `--max-age` days ago (default 730, `0` disables). Skipped for mutable tags, since a moving tag is expected to be old or new at random. Often means the upstream project is abandoned, or you are missing years of security patches.

## `eol` (error or warn)

The version is past end-of-life (error) or within `--eol-warn-days` (default 90, warn), according to [endoflife.date](https://endoflife.date). Covered images: `postgres`, `mysql`, `mariadb`, `redis`, `valkey`, `mongo`, `node`, `nginx`, `python`, `php`, `ruby`, `golang`, `ubuntu`, `debian`, `alpine`, `rabbitmq`, `elasticsearch`, `traefik`, `grafana`, `memcached`. The image is matched by its last path segment (`library/postgres`, `bitnami/postgres` and `mirror.example/postgres` all map to PostgreSQL). Tags are matched on their leading version (`16.2-alpine` → cycle `16`). Debian codenames (`bookworm`) are understood.

Set `IMGAUDIT_EOL_API` to point at a mirror of the API (useful in air-gapped CI).

## `unverifiable` (info)

The registry could not be queried: private image without credentials, rate limit, network error. This is informational and **never fails the build**.
