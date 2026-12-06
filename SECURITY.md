# Security policy

## Reporting a vulnerability

Please report vulnerabilities privately through GitHub's **Security → Report a vulnerability** form on this repository. Do not open a public issue. You can expect an acknowledgement within a few days.

## Supply-chain notes

- Release binaries are statically linked, built by GoReleaser in GitHub Actions from a tagged commit, and published with a `checksums.txt`. The GitHub Action verifies the SHA-256 of what it downloads.
- imgaudit only issues read-only `GET` requests to the registries and to endoflife.date.
- Registry credentials are read from the standard Docker config and are sent only to the token endpoint named by that registry's own `WWW-Authenticate` challenge.
