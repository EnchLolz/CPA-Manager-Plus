# Personal fork

This repository is EnchLolz's fork of [seakee/CPA-Manager-Plus](https://github.com/seakee/CPA-Manager-Plus).
Stable upstream releases are merged into the personal branch, preserving the
custom features below. Kiwi tests and deploys the result automatically.

## Branches and tags

| Ref | Meaning |
|---|---|
| `main` | Legacy upstream mirror, no longer used by the updater. |
| `personal` | Stable upstream release plus the personal modifications. |
| `auto-update-candidate` | Dedicated local branch on Kiwi for integration and validation. |
| `ench-vX.Y.Z-N` | Deployable build N on top of upstream `vX.Y.Z`. Triggers the image workflow. |

## What the patches add

- **[Shared access](../apps/docs/en/gateway/shared-access.md)** gives each client
  a revocable key for selected models on `/share/v1`. The panel and management API
  support optional expiration and optional usage caps independently. The gateway
  records usage even when both limits are off.
- **Overview page** at `/` (`apps/web/src/features/overview`): what is left per
  provider and account. It lists every enabled account in routing order, each with
  a pin and a refresh button. The mark on each bar is the even pace, and a bar turns
  yellow when it would run out before its reset.
  "Sign in again" renews a Claude or Codex login in place: open the provider's
  page, paste the localhost address back. It confirms that the intended account was
  renewed, because CPA saves the login under whichever account the browser used.
- **Fable allowance** (`internal/worker/fable.go`): every Claude response lists the
  account's model-scoped weekly allowances in its `Unified-Usage-Scopes` header,
  whichever model was asked. The worker reads the latest one per account from the
  usage ledger, so the Fable bar is current even on accounts that serve other
  models. The allowance has an opaque id, learned from Fable responses. A plan
  without it, such as Pro, shows no Fable bar.
- **Usage page** at `/usage` (`apps/web/src/features/usage`): a 90-day heat map
  (requests, requests at once, cache hits or failures), then for the chosen range
  requests at once, latency, cache hit rate with savings, failure rate with reasons,
  and cost, tokens and requests by provider, model and time. It reads these
  endpoints under `GET /v0/management/usage-metrics` (`internal/service/usagemetrics`):
  - the path itself: usage per model and time bucket, from the hourly pricing rollups
  - `/activity`: one entry per hour, including the most requests running at once
  - `/failures`: failed requests by HTTP status
  - `/live`: the accounts that served requests in the last 30 minutes
- **Navigation** (`components/layout/personalNav.ts`): Overview and Usage, with every
  upstream page under Manage. It rearranges upstream's finished menu, so new upstream
  pages appear by themselves. Theme overrides live in `apps/web/src/styles/personal.scss`, loaded last.
- **Missing model prices** (`model_price_fill.go`): every six hours, looks up prices
  for models used in the last week that have none. Stored prices are never changed.
- **Claude quota worker** (`apps/manager-server/internal/worker/claude_quota.go`):
  polls every Claude credential's usage every five minutes and persists the
  account-wide and model-family weekly windows as quota snapshots. Rejected logins
  back off for up to an hour, but a renewed credential is read on the next poll.
- **Reset-priority routing** (`claude_reset_priority.go`): when
  `CLAUDE_RESET_PRIORITY=true`, enabled Claude credentials with quota left share
  one CPA `priority`, and CPA spreads sessions over them by `weight`. A weight
  follows the pace that would use up the account's weekly quota exactly at its
  reset: plan size x quota left / time to reset, limited by what its 5-hour window
  still allows. Plan sizes are measured weekly allowances (Max 20x : Team : Pro =
  8 : 4 : 1). Weights change only when a share drifts, because CPA restarts its
  rotation on every change. Accounts with a spent 5-hour window, an unknown quota
  or a spent weekly quota follow at lower priorities. This needs
  `routing.strategy: weighted-round-robin` in CPA's config; with `round-robin`
  the accounts are used equally.
- **Codex tier routing** (`codex_tier_priority.go`): when `CODEX_TIER_PRIORITY=true`,
  enabled Codex credentials are prioritized by subscription tier, default
  `CODEX_TIER_ORDER=plus,pro,promax`, so the Plus subscription is spent first.
  When a preferred account has quota again, sessions that moved to a later tier
  are released so they return to it.
  The tier comes from the credential's `plan_type` or the file name suffix.
- Both workers report to `GET /v0/management/routing-priority`, which the
  Overview uses to order accounts.
- **Stale cooldowns** (`cpa_cooldown.go`): CPA benches an account until the reset
  time in the provider's rejection and does not look again. When the provider
  reports quota left before then, both workers clear the cooldown.
- **Manual pin** (`routing_pin.go`): the pin on an Overview row puts that
  credential at #1 while the worker keeps ordering the rest. It applies at once
  through `PUT /v0/management/routing-priority/pin` (`DELETE ?provider=` to unpin)
  and is stored in `$USAGE_DATA_DIR/<provider>-routing-pin.json`. A Claude pin ends
  at that account's weekly reset by default. Pass `"persistent": true` in the
  pin request to keep it across resets. Either Claude pin is skipped while its
  weekly limit is used up. A Codex pin lasts until unpinned. Pins on disabled or removed credentials are
  dropped. CPA session affinity keeps running sessions on their current account,
  so a pin moves new sessions first.
- **Account value comparison** in Credential Management.

## How it runs on 2.x

Upstream 2.x has two ways to run. Its hosted Full Web mode puts the console behind
secret URL prefixes, bundles CLIProxyAPI or connects to one, and starts from a setup
or upgrade wizard. The fork uses the other one, which keeps the addresses and the
separate CLIProxyAPI of 1.x: `/management.html`, `/v0/management/...` for the manager's
own API, and `/share/v1`. Upstream calls it the legacy posture and may remove it in a
later 2.x. Then the fork has to move to the hosted mode, and `/share/v1` and the
`routing-priority` and `usage-metrics` endpoints need a place in its allowlists.

- `bin/personal/Dockerfile` builds the manager alone.
- `apps/web/vite.manager.config.ts` builds the single-file panel with every manager
  feature. Upstream's own single file, Panel Lite, leaves them out.
- `cpa-manager-plus adopt-v1-data --db-path PATH` moves a copy of a 1.x database to
  2.x. The updater runs it on every copied volume; a 2.x database stays as it is.
  1.x cannot open the result, so rolling back means the old container and its volume.
- `latest_only` on `/v0/management/quota-snapshots/query` returns the current limits
  without the accounting cycle and forecast, which re-read a week of observations for
  every window. Overview and the desktop bar poll with it.
- Shared keys create their own table. Upstream's migration must not contain it,
  because its upgrade tooling verifies the exact set of tables.
- All calls to CLIProxyAPI use `/v8/management`.

## Automatic updates on Kiwi

A persistent user timer, `cpamp-auto-update.timer`, checks the latest stable
GitHub release every 15 minutes. It runs while the Mac is offline. The dedicated
checkout is `~/.local/state/cpamp-auto-update/repo`; do not edit it manually.

The updater fetches `personal` and upstream tags, merges the latest stable
release, runs frontend lint/type checking/tests, repository tests and all Go
tests in the container toolchains declared by upstream, then builds the image.
It smoke-tests the panel in an isolated container, pushes the tested commit to
`personal`, and deploys on Kiwi. SSH authentication avoids the GitHub Actions
workflow-token restriction. The old Actions sync workflow has been removed.
The optional `personal-image.yml` workflow remains for manual GHCR publishing.

Deployment preserves the existing environment, Tailscale port binding and
restart policy. It stops the manager, copies its complete data volume, then
starts the new image with that copy. The original container and data remain
available for automatic rollback if the replacement fails its health checks.
Two prior deployments are retained. The updater has a lock and a persistent
recovery journal for interrupted deployments. There is a brief interruption
while data is copied and the replacement starts.

Merge conflicts and failed validation invoke an isolated Codex repair agent.
It reads the three Git versions and preserves the custom behavior described in
`bin/personal/agent-instructions.md`. The updater independently checks, commits,
tests and builds each repair. A fresh, read-only agent reviews repaired changes
before publication. Rejected reviews feed another repair attempt.

There are at most three repairs in one run, each limited to 15 minutes. Exhausted
or unsuccessful repairs leave the current deployment running and retry after
six hours, or immediately when the personal/upstream revision changes. This
automates attempts, not a guarantee that every possible conflict is solvable.

The agent has a disposable tracked-file copy and read-only Git metadata. It has
no SSH keys, Docker socket, production data, or model gateway credential. Its
internal Docker network reaches a host-side broker that allows only model
inference endpoints. The broker uses an existing CLIProxyAPI key; the agent sees
only a short-lived broker token. The configured model and reasoning level come
from Kiwi's existing Codex configuration when installed. Credentials live in
`~/.local/state/cpamp-auto-update/agent-config.json`, mode 600, outside Git.

Agent edits to updater/CI controls, generated dependency locks, changelogs and
test deletions are rejected. Normal checks run outside the agent's environment.
Repair transcripts and review decisions are kept under `agent-runs/` in the
state directory. Validation and build output are in `validation.log` and
`build.log`. Interrupted agent containers/networks are cleaned up automatically.

Stable releases are tracked, not unreleased commits on upstream main. Changes
only to updater controls/documentation run the updater tests and install the
new control files without restarting an otherwise current manager.

Inspect the service and its machine-readable result:

```bash
systemctl --user status cpamp-auto-update.timer cpamp-auto-update.service
journalctl --user -u cpamp-auto-update.service -n 100
cat ~/.local/state/cpamp-auto-update/status.json
```

The service uses an installed copy of `bin/personal/auto-update.py`, updated
atomically together with the resolver files after successful validation. Its
`CPAMP_REPO` points at the separate checkout. Both units are in `bin/personal/`.
To install or refresh the agent configuration on Kiwi, run
`bash bin/personal/install-agent.sh` from that checkout while the updater is idle.

To deploy a pushed `personal` commit without waiting for an upstream release:

```bash
bin/personal/deploy-kiwi.sh
```

It builds on Kiwi and switches with the updater's own transactional deploy. Use it
while the updater skips runs, as it does when upstream's latest release is a new major
version. `EVOLVE_DIRECT_MAJOR` in
`~/.config/systemd/user/cpamp-auto-update.service.d/shared-releases.conf` holds the
major it follows; change it only after a verified migration.

To trigger a check or disable automatic updates:

```bash
systemctl --user start cpamp-auto-update.service
systemctl --user disable --now cpamp-auto-update.timer
```

Manual rollback: stop the timer, stop/remove the current manager, rename the
chosen `cpa-manager-plus-rollback-<timestamp>` container to `cpa-manager-plus`,
and start it. Each rollback container retains its own original data volume.
Rolling back data also rolls back usage records collected after that update.
