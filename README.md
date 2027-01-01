<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="logo-white.svg">
  <img src="logo.svg" alt="CPAMP (CPA Manager Plus) Logo" width="260">
</picture>

<h1>CPAMP — CPA Manager Plus</h1>

<p><strong>Self-Hosted AI Gateway Observability, Cost Analytics &amp; Operations Control Plane</strong></p>

<p>
  Inspect every request across your self-hosted <strong>CPA / CLIProxyAPI v8</strong> gateway — persist local SQLite request traces &amp; redacted failure diagnosis, attribute <code>models.dev</code>-first token costs, monitor quota &amp; provider health, and manage encrypted client keys with zero prompt storage.
</p>

<p>
  <strong><a href="https://cpamp-demo.seakee.dev/">Live Demo</a></strong> ·
  <strong><a href="#quick-start">Quick Start</a></strong> ·
  <strong><a href="https://cpamp-docs.seakee.dev/en/">Docs</a></strong> ·
  <a href="https://cpamp.seakee.dev/">Homepage</a> ·
  <a href="https://cpamp-docs.seakee.dev/v1/en/">1.x Docs</a>
</p>

<p>
  <sub>
    <strong>English</strong> ·
    <a href="README_CN.md">简体中文</a> ·
    <a href="README_JA.md">日本語</a>
  </sub>
</p>

<p>
  <a href="https://github.com/cpamp-hq/cpamp/releases/latest"><img src="https://img.shields.io/github/v/release/cpamp-hq/cpamp?style=flat&label=Stable&logo=github&logoColor=white&labelColor=041634&color=0A5EFF" alt="Stable Release"></a>
  <a href="https://github.com/cpamp-hq/cpamp/stargazers"><img src="https://img.shields.io/github/stars/cpamp-hq/cpamp?style=flat&label=Stars&logo=github&logoColor=white&labelColor=041634&color=2563EB" alt="GitHub Stars"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/cpamp-hq/cpamp?style=flat&label=License&labelColor=041634&color=0891B2" alt="MIT License"></a>
  <br>
  <a href="https://github.com/router-for-me/CLIProxyAPI"><img src="https://img.shields.io/badge/CPA%20Engine-v8%20Native-0A5EFF?style=flat&labelColor=041634" alt="CPA v8 Native"></a>
  <a href="#quick-start"><img src="https://img.shields.io/badge/Platforms-Docker%20%7C%20Linux%20%7C%20macOS%20%7C%20Windows-1294FA?style=flat&logo=docker&logoColor=white&labelColor=041634" alt="Docker, Linux, macOS, Windows"></a>
  <a href="https://t.me/cpa_mp"><img src="https://img.shields.io/badge/Telegram-%40cpa__mp-06B6D4?style=flat&logo=telegram&logoColor=white&labelColor=041634" alt="Telegram Community"></a>
</p>

<br>

<a href="https://cpamp-demo.seakee.dev/">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="img/v2/hero-demo-dark.webp">
    <img src="img/v2/hero-demo-light.webp" alt="CPAMP v2 CLIProxyAPI control plane walkthrough: gateway dashboard, SQLite request tracing, token cost analytics, quota health, and plugin ecosystem" width="840">
  </picture>
</a>

<sub>Both the <a href="https://cpamp-demo.seakee.dev/">v2 Live Demo</a> and <a href="https://cpamp-demo.seakee.dev/v1/">1.x Demo</a> use fictional synthetic data only — they do not connect to or monitor a real CPA instance.</sub>

</div>

> [!IMPORTANT]
> CPAMP v2 is now GA (`v2.0.0`) and the primary baseline: `releases/latest` tracks v2, and `seakee/cpamp` / `ghcr.io/cpamp-hq/cpamp` publish `:2.0.0` / `:latest` / `:slim` / `:2` / `:2.0` for the **`slim`** image (no bundled CPA) plus `:2.0.0-full` / `:full` for the **`full`** image (bundled CPA `v8.1.29`). **1.x Stable (`maint/1.14`)** enters a 90-day limited maintenance window through `2027-03-30`: `:1` / `:1.14` track 1.x maintenance releases on the legacy 1.x repositories `seakee/cpa-manager-plus` (Docker Hub) and `ghcr.io/seakee/cpa-manager-plus` (GHCR) — not on `seakee/cpamp` — while `:latest` on `seakee/cpa-manager-plus` stays frozen on 1.x and is not moved to v2 ([CPA version policy](https://cpamp-docs.seakee.dev/en/reference/releases.html#cpa-version-policy)).

## What Is CPAMP v2?

**CPA routes your model traffic; CPAMP makes the entire gateway visible, operable, and resilient.** Model execution and upstream auth always stay inside [CPA / CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) — CPAMP never reads or stores prompt payloads, and ships in two delivery models:

- **CPAMP Full Mode (v2 Control Plane)** — A single-stack local runtime (`cpamp-launcher`) uniting Ingress (`:18317`), Manager Server, Runtime Supervisor, SQLite observability, and optional managed CPA `v8` behind isolated random control & inference prefixes. Supports **New Managed**, **Adopt**, and **External** CPA `v8` topologies across multi-arch Docker and 6-platform Native packages.
- **CPAMP Lightweight Panel (Panel Lite)** — A zero-overhead single-file `management.html` served directly by CPA `:8317/management.html` (`panel-github-repository: https://github.com/cpamp-hq/cpamp`) when you only want a cleaner UI with no extra service or database.

## Key Features

- **Multi-Provider Control & Encrypted Client Keys** — Manage OpenAI-compatible and multi-provider gateway configurations, structured credential imports, and AES-GCM encrypted Client API Keys under isolated control/inference prefixes.
- **Persistent SQLite Request Monitoring & Redacted Diagnosis** — Search live and historical requests by account, key, trace, latency, or cache hit, inspect redacted failure evidence, and import/export JSONL.
- **Token Cost & Usage Analytics** — Attribute spend across input, output, reasoning, cache, service-tier, and long-context tokens with **`models.dev`-first** pricing (plus LiteLLM, OpenRouter, and local overrides).
- **Annual Story (Full Web)** — Open from the top navigation bar (or the Dec–Jan seasonal Dashboard banner) for a 9-act interactive yearly recap of token scale, cache savings, peak days, and concurrency. Every act supports local WYSIWYG PNG snapshots, plus an Obsidian Pass poster and 8-second highlight video rendered directly in the browser.
- **Quota Visibility, Provider Health & Recovery** — Track live quota windows and reset forecasts for observable providers, run scheduled health checks, configure rate-limit cooldown policies, and triage failures. When a quota window relies on raw events, deletions outside that window alone do not mark its history incomplete.
- **Third-Party Plugin Ecosystem & Native OAuth** — Same-origin CPAMC plugin hosting with automatic declared-route forwarding in Full Web, curated registry via [CPAMP Plugins Store](https://github.com/cpamp-hq/plugins-store), optional `schemaVersion: 1` Extension Manifests, **Plugin Host Bridge v1** with `2 MiB` `/v8/management/plugin-routes/*` proxying, and a unified native OAuth grid.
- **Zero-Telemetry Self-Hosted Operations** — Single `/data` volume, Ed25519-signed slot self-updates with 60s Trial Rollback (Docker & Linux Native), with native CPA management via `/v8/management/*`.

<table>
  <tr>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/monitoring">Request Monitoring &amp; Tracing</a></strong><br>
      <sub>SQLite request history, trace latency &amp; redacted failure diagnosis</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/monitoring-dark.webp"><img src="img/v2/monitoring-light.webp" alt="CPAMP v2 CLIProxyAPI request monitoring and redacted failure diagnosis" width="420"></picture>
    </td>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/usage-analytics">Token &amp; Cost Analytics</a></strong><br>
      <sub>Input, output, reasoning &amp; cache spend with models.dev pricing</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/usage-analytics-dark.webp"><img src="img/v2/usage-analytics-light.webp" alt="CPAMP v2 AI gateway token usage and cost analytics dashboard" width="420"></picture>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/accounts">Accounts, Quotas &amp; Health</a></strong><br>
      <sub>Quota windows, reset forecasts, scheduled checks &amp; plugin drawers</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/credential-quota-dark.webp"><img src="img/v2/credential-quota-light.webp" alt="CPAMP v2 multi-provider account health and quota window tracker" width="420"></picture>
    </td>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/plugins">Plugin Ecosystem &amp; Store</a></strong><br>
      <sub>CPAMP Plugins Store, Plugin Host Bridge v1 &amp; CPAMC compatibility</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/plugins-dark.webp"><img src="img/v2/plugins-light.webp" alt="CPAMP v2 plugin ecosystem, CPAMP Plugins Store, and Plugin Host Bridge" width="420"></picture>
    </td>
  </tr>
</table>

## Quick Start

> [!CAUTION]
> **Never mount a 1.x `/data` volume directly into a v2 container.** UID ownership (`10002:10002`) and schemas differ; use `bin/upgrade-cpamp-v2.sh` for offline preflight, copy-in, and reconciliation.

### Docker (v2 Single-Image, Recommended)

Replace `CPAMP_PUBLIC_ORIGIN` with your externally reachable `http(s)://host[:port]` (multi-arch `linux/amd64` & `linux/arm64` published on `seakee/cpamp` and `ghcr.io/cpamp-hq/cpamp`; `-full` / `:full` bundles CPA `v8.1.29`, while `slim` tags `:2.0.0` / `:latest` / `:slim` / `:2` / `:2.0` omit it):

```bash
export CPAMP_VERSION=2.0.0
export CPAMP_PUBLIC_ORIGIN=http://127.0.0.1:18317

docker run -d \
  --name cpamp \
  --restart unless-stopped \
  --stop-timeout 150 \
  -p 18317:18317 \
  -v cpamp-data:/data \
  -e CPAMP_PUBLIC_ORIGIN="$CPAMP_PUBLIC_ORIGIN" \
  seakee/cpamp:"${CPAMP_VERSION}-full"

docker exec -u 10002:10002 cpamp cpamp initialize
```

1. Open the short-lived **Handoff** URL printed by `cpamp initialize` to set your Admin Key, confirm independent randomized control/inference prefixes, choose **New Managed / Adopt / External**, and save the one-time first **Client API Key**.
2. Inspect saved access URLs anytime (read-only): `docker exec -u 10002:10002 cpamp cpamp access show`.
3. Never pass `--init` or `--pid=host`, never mount `docker.sock`, and never publish internal ports (`8317`, `18319`, `9081`). `/management.html` returns `404` in Full Mode.

For Docker Compose (`docker-compose.yml`), host-directory bind storage (`docker-compose.bind.yml`), or AI Agent deployment playbooks, see the [v2 Docker Guide](https://cpamp-docs.seakee.dev/en/deployment/docker.html).

<details>
<summary><strong>Other Deployment Options:</strong> 6-Platform Native · Panel Lite (<code>management.html</code>) · 1.x Stable</summary>

- **Native Packages (6 Platforms)**: Prebuilt archives for `linux`, `darwin`, and `windows` (`amd64` & `arm64`) on [GitHub Releases](https://github.com/cpamp-hq/cpamp/releases). On Linux: `sudo /opt/cpamp/cpampctl install --home /opt/cpamp && sudo systemctl start cpamp.service`, then `sudo env USAGE_DATA_DIR=/opt/cpamp/data /opt/cpamp/bin/cpamp initialize`. Manage services via `cpampctl` / `cpampctl.ps1`. Online slot self-updates and managed CPA updates are **Linux-only**; macOS/Windows upgrade by backing up `data.key` + `data/` and replacing the archive ([v2 Native Guide](https://cpamp-docs.seakee.dev/en/deployment/native.html)).
- **Panel Lite (`management.html`)**: Set `panel-github-repository: https://github.com/cpamp-hq/cpamp` in CPA config to serve CPAMP directly at CPA `:8317/management.html` with no extra container or database ([Panel Lite Guide](https://cpamp-docs.seakee.dev/en/deployment/cpa-panel.html)).
- **1.x Stable (`maint/1.14`, maintenance-only)**: Use the 1.x installer (`CPAMP_DRY_RUN=1` previews first; see [1.x Installer Guide](https://cpamp-docs.seakee.dev/v1/en/deployment/installer.html)):

```bash
curl -fsSLO https://raw.githubusercontent.com/cpamp-hq/cpamp/maint/1.14/bin/install-cpamp.sh
bash install-cpamp.sh
```

</details>

## Architecture & Deployment Modes

| Mode | Best for | Runtime & Entry |
| --- | --- | --- |
| **CPAMP Full Mode (v2)** *(Recommended)* | Full history, cost analytics, health checks & plugin ecosystem | Single container (`:18317`) or 6-platform Native; random prefixes |
| **CPAMP Panel Lite** | Single-file HTML UI replacement with zero extra service/DB | Directly at CPA `:8317/management.html` |
| **Official CPAMC** | Upstream [CLI Proxy API Management Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center) UI | Directly at CPA `:8317/management.html` |
| **CPAMP 1.x (`maint/1.14`)** | Existing 1.x production stacks (maintenance-only) | Legacy Manager Server `:18317/management.html` |

```mermaid
flowchart LR
  User["Browser / Coding Agents / SDKs"] -->|":18317 (only public port)"| Ingress["Ingress<br/>Randomized Control &amp; Inference Prefixes"]
  subgraph Stack["CPAMP v2 Single Container / Native Home (PID 1: cpamp-launcher)"]
    Ingress --> Manager["Manager Server<br/>(private :18319)"]
    Ingress --> CPA["CPA v8 Gateway<br/>(private :8317)"]
    Manager --> CPA
    Manager --> Data[("/data Volume<br/>SQLite · data.key · Archives")]
    Sup["Runtime Supervisor<br/>(private :9081)"] -. supervises .-> Manager
    Sup -. supervises .-> CPA
  end
```

Choose **`-full`** (bundles pinned CPA `v8.1.29` on `v2.0.0` GA and later) or **`slim`** (no `-full` suffix, connects to existing CPA `>= v8.0.55`). In **External** mode, model clients continue calling the external CPA endpoint directly.

In External mode, **Management API reachable** on the Runtime page means Manager reached the CPA Management API. It does not confirm that a model can serve inference requests. If the check fails, the page shows **Unknown** rather than the last successful result.

<details>
<summary><strong>1.x → v2 Offline Migration, 60s Trial Rollback &amp; CPA v8.2.0 management compatibility</strong></summary>

- **Offline 1.x → v2 Migration**: On Docker, run `bin/upgrade-cpamp-v2.sh` without `--confirm` for a read-only preflight plan, then execute with `--confirm` (add `--authorize-cpa-stop-import` for managed 1.x CPA; supports `--rollback`, leaves 1.x volumes untouched). On Native, use `cpampctl migrate-from-v1` (preflight without `--confirm` on Linux, or `--dry-run` on macOS/Windows).
- **Self-Updates & 60s Trial Rollback**: Checks isolated `update-index-v2.json`. Docker and Linux Native verify Ed25519-signed slot archives, hand off activation asynchronously (`202 Accepted`) to survive short reverse-proxy timeouts, replace the launcher in place via `unix.Exec`, and run a 60-second Trial Watchdog that rolls back automatically on health failure.
- **CPA v8.2.0** removed its built-in `/v0/management/*` endpoints. CPAMP v2.0.3 may report 404s when refreshing monitoring channels or downloading account files. This branch uses `/v8/management/*` first for both operations. Channel reads and file downloads were tested against CPA v8.1.29 and v8.2.0. These fixes are not included in v2.0.3. Manager-owned endpoints and plugin routes can still use v0. For CPAMP 1.x, pin a compatible CPA or migrate to a v2 build containing the fixes.

</details>

## Privacy & Security

- **Zero Telemetry** — No phone-home analytics, SDKs, or registration; outbound traffic occurs only for CPA and explicit user-triggered actions (updates, OAuth, provider checks, plugin releases, model price sync).
- **Atomic `/data` Backups** — Back up `usage.sqlite`, `usage.sqlite-wal`, `usage.sqlite-shm`, `data.key`, and `usage-archives/` together while stopped or checkpointed.
- **Redacted Exports** — Normal APIs and JSONL exports emit redacted failure summaries, never raw upstream response bodies or stored raw JSON.
- **Plugin Trust Boundary** — Enabled plugins render same-origin for CPAMC compatibility (enable only trusted plugins); Manager Server strips `Set-Cookie`/origin-wide directives, enforces `SAMEORIGIN`/`no-referrer`/`nosniff`/Fetch Metadata checks, and mediates plugin API calls via `Plugin Host Bridge v1` without exposing host credentials.
- **Authorized Use Boundary** — CPAMP is a self-hosted observability and operations control plane intended solely for operators managing their own authorized gateway instances and provider credentials; it never hosts, resells, or proxies third-party model traffic.
- **Vulnerability Disclosure** — Report security issues privately via [GitHub Security Advisories](https://github.com/cpamp-hq/cpamp/security/advisories/new) per [SECURITY.md](SECURITY.md).

## Documentation & FAQ

| Task | Guide |
| --- | --- |
| Choose a panel or deployment mode | [Choosing A CPA Panel](https://cpamp-docs.seakee.dev/en/guide/choosing-a-panel.html) · [Panel Lite](https://cpamp-docs.seakee.dev/en/deployment/cpa-panel.html) |
| Deploy v2 (Docker or 6-platform Native) | [v2 Docker Guide](https://cpamp-docs.seakee.dev/en/deployment/docker.html) · [v2 Native Guide](https://cpamp-docs.seakee.dev/en/deployment/native.html) |
| Upgrade v2 or migrate from 1.x | [Updating CPAMP (v2)](https://cpamp-docs.seakee.dev/en/operations/update.html) · [Migration From CPA-Manager](https://cpamp-docs.seakee.dev/en/migration/from-cpa-manager.html) |
| Build & integrate third-party plugins | [Plugin Development & Host Bridge](https://cpamp-docs.seakee.dev/en/reference/plugin-development.html) |
| Configure clients, providers & accounts | [Client Access](https://cpamp-docs.seakee.dev/en/gateway/clients.html) · [AI Providers](https://cpamp-docs.seakee.dev/en/manual/ai-providers.html) · [Accounts](https://cpamp-docs.seakee.dev/en/manual/accounts.html) |
| Backup `/data`, reset key, troubleshoot | [Backup](https://cpamp-docs.seakee.dev/en/operations/backup.html) · [Reset Admin Key](https://cpamp-docs.seakee.dev/en/operations/reset-admin-key.html) · [Troubleshooting](https://cpamp-docs.seakee.dev/en/troubleshooting/request-monitoring.html) |

<details>
<summary><strong>Frequently Asked Questions (FAQ)</strong></summary>

- **Does CPAMP inspect or store my LLM prompts?** No. Model routing and upstream auth always execute inside CPA / CLIProxyAPI; CPAMP records usage metadata, token/cost accounting, and redacted error summaries without storing prompt payloads.
- **What is the difference between Panel Lite and v2 Full Mode?** Panel Lite replaces CPA's built-in `:8317/management.html` with a single HTML file and zero extra services. v2 Full Mode runs the integrated single-stack control plane (`:18317` with randomized prefixes) for persistent SQLite request history, cost analytics, scheduled health checks, quota visibility, and the Plugin Host Bridge.
- **Which AI providers are supported?** Everything supported by CPA — including OpenAI-compatible endpoints and all major upstream providers configured in CPA. Quota window tracking covers providers that expose observable quota signals, and scheduled health checks cover supported providers documented in the [AI Providers guide](https://cpamp-docs.seakee.dev/en/manual/ai-providers.html).
- **Can I connect an existing CPA `v8` instance instead of using the bundled one?** Yes. Use the `slim` image (or select **Adopt** / **External** during `cpamp initialize`) with any CPA `>= v8.0.55`.

</details>

<details>
<summary><strong>Local Development, Testing &amp; Release Workflow</strong></summary>

```bash
# Web (apps/web)
npm install && npm run dev
npm run type-check && npm run lint && npm run test && npm run build

# Go services (apps/manager-server, apps/ingress, apps/runtime-supervisor)
(cd apps/manager-server && go test -race ./... && go vet ./...)
(cd apps/ingress && go test ./... && go vet ./...)
(cd apps/runtime-supervisor && go test ./... && go vet ./...)

# Local Docker build (full via docker-compose.yml; slim via docker-compose.manager.yml)
export SOURCE_COMMIT="$(git rev-parse HEAD)"
docker compose up --build -d
```

Versioned release notes (`zh`/`en`/`ja`), `npm run release:validate`, and `.github/workflows/release.yml` follow [`docs/release.md`](docs/release.md). User documentation lives in [cpamp-hq/docs](https://github.com/cpamp-hq/docs).

</details>

## Community, Sponsors & License

- **Community & Feedback**: [Telegram](https://t.me/cpa_mp) · [GitHub Issues](https://github.com/cpamp-hq/cpamp/issues) · [GitHub Discussions](https://github.com/cpamp-hq/cpamp/discussions)
- **Sponsor CPAMP**: Interested in sponsoring development? [Become a sponsor](mailto:seakee23@gmail.com?subject=CPAMP%20Sponsorship)
- **Acknowledgements**: [CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI), [CLI Proxy API Management Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center), and the [Linux.do](https://linux.do/) community.

### More Projects

<table>
  <tr>
    <td width="204" align="center" valign="middle">
      <a href="https://github.com/seakee/MaskRail">
        <picture>
          <source media="(prefers-color-scheme: dark)" srcset="https://raw.githubusercontent.com/seakee/MaskRail/main/assets/readme/maskrail-logo-dark.svg">
          <img src="https://raw.githubusercontent.com/seakee/MaskRail/main/assets/readme/maskrail-logo.svg" alt="MaskRail" width="164">
        </picture>
      </a>
    </td>
    <td valign="middle">
      <p><strong><a href="https://github.com/seakee/MaskRail">MaskRail</a></strong> · <code>AGPL-3.0</code> · <a href="https://github.com/seakee/MaskRail">GitHub</a> · <a href="https://www.maskrail.com/">Website</a> · <a href="https://doc.maskrail.com/">Docs</a></p>
      <p>Local-first privacy &amp; secret redaction toolkit for logs, configs, W3C HAR traces, screenshots, and PDFs — 0 uploads, 20 built-in rule packs / 116 rules, Web / CLI / MCP. Pair <strong>CPAMP</strong> with <strong>MaskRail</strong> to sanitize logs, configs, and screenshots locally before sharing issues or prompting AI.</p>
    </td>
  </tr>
</table>

[MIT](LICENSE) — Copyright 2026 Seakee. Bundled CPA and third-party notices ship offline in `provenance.json`, container `/usr/local/share/licenses/`, Native `share/licenses/`, and the Web UI Licenses dialog.
