# AGENTS.md

For AI coding agents working on nautilus itself. (`naut agents` writes a
different AGENTS.md into a user's automation project; that one comes from
`cmd/naut/templates/AGENTS.md.tmpl`.)

## Fork development and upstream submissions

This repository is the `gregorbednov/nautilus` fork of
`joyautomation/nautilus`. This copy of `AGENTS.md` is specific to the fork.
Keep the file and any commit that changes it out of patch series and pull
requests sent to `joyautomation/nautilus`. Keep upstream's own instructions
as they are.

Use `dev/fork-integration` for development and local integration. It combines
the upstream sync and CJ1 IEC work with the VSIX unpacking patch. The fork's
`main` follows the review and `ci-ok` rules below. Ask JoyAutomation for review
when a self-contained patch is ready to submit.

Prepare each upstream submission on a clean branch from the current
`joyautomation/nautilus` base. Cherry-pick the commits for that submission
individually. Before exporting patches or opening the upstream PR, set
`upstream_base` to that upstream commit and verify that both commands pass.

```sh
git diff --exit-code "$upstream_base"...HEAD -- AGENTS.md
test -z "$(git rev-list "$upstream_base"..HEAD -- AGENTS.md)"
```

The merged branches `omron-c1j-experiment` and `research-base` were retired.
Keep branches that back open PRs. Keep `omron-cj1-experiment` as a reference
for its separate merge, `omron-cj1-research` for the CJ1/N1 work, and
`omron-nb-hmi` for its NB10W export changes. The Nixpkgs lock update is a
separate change on `chore/update-nixpkgs-2026-12-11`.

## Repository rules

Read [CONTRIBUTING.md](CONTRIBUTING.md) first. It has the commands and
the rules, and this file doesn't repeat them. In short:

- **Build and test:** `go build ./... && go vet ./... && go test ./...`.
  The HMI kit, the VS Code extension and the docs site have their own npm
  checks; see the table in CONTRIBUTING.md.
- **`ci-ok` is the only gate.** Never merge without it green, never use
  auto-merge or an admin bypass.
- **A change needs a test that fails without it.** Mutation-check the
  test (break the code, see it go red, restore it) and say so in the PR.
- **Context map:** `docs/design/context-map.md` decides which package may
  import which; `go test ./internal/contextmap/` enforces it. Change the
  map before the code.
- **Public repo:** no customer, site or vendor-contact names, real tag
  names, IPs, serials or credentials anywhere, commit messages included.
- **Go API:** only `io`, `runtime`, `server`, `acceptance` and a few named
  seam interfaces are stable (CONTRIBUTING.md, "Go API"). The rest is
  internal. Templates and examples may import only the stable packages.
