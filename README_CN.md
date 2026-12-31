<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="logo-white.svg">
  <img src="logo.svg" alt="CPAMP (CPA Manager Plus) 标志" width="260">
</picture>

<h1>CPAMP — CPA Manager Plus</h1>

<p><strong>自托管 AI 网关可观测、Token 成本分析与运维控制面</strong></p>

<p>
  看清自托管 <strong>CPA / CLIProxyAPI v8</strong> 网关里的每一次请求——本地持久化 SQLite 请求轨迹与脱敏故障诊断，按 <code>models.dev</code> 优先归因 Token 成本，实时监测配额与渠道健康，并基于 AES-GCM 加密管理客户端密钥且全程零 Prompt 存储。
</p>

<p>
  <strong><a href="https://cpamp-demo.seakee.dev/">在线演示</a></strong> ·
  <strong><a href="#快速开始">快速开始</a></strong> ·
  <strong><a href="https://cpamp-docs.seakee.dev/">文档</a></strong> ·
  <a href="https://cpamp.seakee.dev/zh/">官网</a> ·
  <a href="https://cpamp-docs.seakee.dev/v1/">1.x 文档</a>
</p>

<p>
  <sub>
    <a href="README.md">English</a> ·
    <strong>简体中文</strong> ·
    <a href="README_JA.md">日本語</a>
  </sub>
</p>

<p>
  <a href="https://github.com/cpamp-hq/cpamp/releases/latest"><img src="https://img.shields.io/github/v/release/cpamp-hq/cpamp?style=flat&label=%E7%A8%B3%E5%AE%9A%E7%89%88&logo=github&logoColor=white&labelColor=041634&color=0A5EFF" alt="稳定版发布"></a>
  <a href="https://github.com/cpamp-hq/cpamp/stargazers"><img src="https://img.shields.io/github/stars/cpamp-hq/cpamp?style=flat&label=Stars&logo=github&logoColor=white&labelColor=041634&color=2563EB" alt="GitHub Stars"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/cpamp-hq/cpamp?style=flat&label=%E5%8D%8F%E8%AE%AE&labelColor=041634&color=0891B2" alt="MIT 开源协议"></a>
  <br>
  <a href="https://github.com/router-for-me/CLIProxyAPI"><img src="https://img.shields.io/badge/CPA%20%E5%BC%95%E6%93%8E-v8%20%E5%8E%9F%E7%94%9F-0A5EFF?style=flat&labelColor=041634" alt="CPA v8 原生支持"></a>
  <a href="#快速开始"><img src="https://img.shields.io/badge/%E6%94%AF%E6%8C%81%E5%B9%B3%E5%8F%B0-Docker%20%7C%20Linux%20%7C%20macOS%20%7C%20Windows-1294FA?style=flat&logo=docker&logoColor=white&labelColor=041634" alt="支持 Docker、Linux、macOS、Windows"></a>
  <a href="https://t.me/cpa_mp"><img src="https://img.shields.io/badge/Telegram-%40cpa__mp-06B6D4?style=flat&logo=telegram&logoColor=white&labelColor=041634" alt="Telegram 交流群"></a>
</p>

<br>

<a href="https://cpamp-demo.seakee.dev/">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="img/v2/hero-demo-zh-dark.webp">
    <img src="img/v2/hero-demo-zh-light.webp" alt="CPAMP v2 CLIProxyAPI 控制面演示：仪表盘概览、SQLite 请求监控、Token 成本分析、配额健康与插件生态" width="840">
  </picture>
</a>

<sub><a href="https://cpamp-demo.seakee.dev/">v2 在线演示</a> 与 <a href="https://cpamp-demo.seakee.dev/v1/">1.x 演示</a> 仅使用虚构合成数据，不连接或监控任何真实 CPA 实例。</sub>

</div>

> [!IMPORTANT]
> CPAMP v2 已正式发布 GA（`v2.0.0`）并成为主基线：GitHub `releases/latest` 指向 v2，`seakee/cpamp` / `ghcr.io/cpamp-hq/cpamp` 仓库发布 **`slim`** 镜像（不含内置 CPA）的 `:2.0.0` / `:latest` / `:slim` / `:2` / `:2.0`，以及 **`full`** 镜像（内置 CPA `v8.1.29`）的 `:2.0.0-full` / `:full`。**1.x 稳定版（`maint/1.14`）** 进入 90 天有限维护窗口（至 `2027-03-30`）：`:1` / `:1.14` 在旧版 1.x 仓库 `seakee/cpa-manager-plus`（Docker Hub）与 `ghcr.io/seakee/cpa-manager-plus`（GHCR）跟随 1.x 维护版本，而非 `seakee/cpamp`；`seakee/cpa-manager-plus` 上的 `:latest` 仍冻结在 1.x，不会迁移至 v2（详见[CPA 版本策略](https://cpamp-docs.seakee.dev/reference/releases.html#cpa-version-policy)）。

## CPAMP v2 是什么？

**CPA 负责模型转发，CPAMP 让整个网关可见、可管、可自愈。** 模型路由与上游鉴权始终运行在 [CPA / CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) 内——CPAMP 不读取也不存储 Prompt 正文，并提供两种清晰的交付形态：

- **CPAMP 完整模式（v2 控制面）** — 单栈本地运行时（`cpamp-launcher`）统一整合 Ingress（`:18317` 唯一入口）、Manager Server、Runtime Supervisor、本地 SQLite 可观测账本与可选受管 CPA `v8`，管理与推理入口采用独立随机前缀。支持 **新建托管（New Managed）**、**接管现有（Adopt）** 与 **连接外部（External）** CPA `v8`，提供多架构 Docker 与 6 平台原生安装包。
- **CPAMP 轻量面板（Panel Lite）** — 仅在 CPA 配置 `panel-github-repository: https://github.com/cpamp-hq/cpamp`，零额外容器、零数据库即可由 CPA `:8317/management.html` 直接托管单文件现代化管理界面。

## 核心能力

- **多 Provider 管控与加密客户端密钥** — 统一管理 OpenAI 兼容及多提供商网关配置、结构化凭证导入与 AES-GCM 加密客户端密钥，严格隔离管理与推理前缀。
- **SQLite 持久化请求追踪与脱敏排错** — 按账号、密钥、链路、延迟与缓存检索实时与历史请求，查看脱敏失败诊断并支持 JSONL 导入导出。
- **Token 语义与成本分析** — 按输入、输出、推理、缓存、服务层级与长上下文精确归因费用，优先同步 **`models.dev`** 定价（兼容 LiteLLM、OpenRouter 与本地覆盖）。
- **年度故事（仅 Full Web）** — 从顶部栏动效入口（及每年 12–1 月仪表盘横幅）开启 9 幕沉浸式年度回顾，覆盖 Token 规模、缓存省费、巅峰日与并发节奏；支持每幕本地所见即所得 PNG 截图、高清黑卡海报与 8 秒高光视频纯浏览器离线导出。
- **配额可视、渠道健康与故障恢复** — 实时追踪具备可观测信号的渠道配额窗口与重置预测，执行定时健康巡检、配置限流冷却策略与异常处置队列。 配额窗口依赖原始事件时，不会仅因窗口外有归档删除记录就提示该窗口历史不完整。
- **第三方插件生态与统一原生 OAuth** — 同源托管 CPAMC 插件并在 Full Web 模式下自动转发已声明插件路由，接入官方插件索引仓库 [CPAMP Plugins Store](https://github.com/cpamp-hq/plugins-store)，支持可选 `schemaVersion: 1` 扩展清单、**Plugin Host Bridge v1** 与 `2 MiB` `/v8/management/plugin-routes/*` 代理，以及统一原生 OAuth 登录网格。
- **零遥测自托管运维** — 单一 `/data` 数据目录，支持 Ed25519 签名 Slot 自更新与 60 秒试用自动回滚（Docker 与 Linux 原生），并已全面迁移至 `/v8/management/*` 以平滑应对上游 `2027-01-01` `/v0/management` 移除。

<table>
  <tr>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/monitoring">请求监控与链路追踪</a></strong><br>
      <sub>SQLite 请求历史、延迟分布与脱敏失败诊断</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/monitoring-zh-dark.webp"><img src="img/v2/monitoring-zh-light.webp" alt="CPAMP v2 CLIProxyAPI 请求监控与脱敏失败诊断" width="420"></picture>
    </td>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/usage-analytics">Token 与成本分析</a></strong><br>
      <sub>细分 Token 语义与 models.dev 优先计费</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/usage-analytics-zh-dark.webp"><img src="img/v2/usage-analytics-zh-light.webp" alt="CPAMP v2 AI 网关 Token 用量与成本分析仪表盘" width="420"></picture>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/accounts">账号配额与健康巡检</a></strong><br>
      <sub>多渠道配额窗口、重置预测、定时巡检与插件抽屉</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/credential-quota-zh-dark.webp"><img src="img/v2/credential-quota-zh-light.webp" alt="CPAMP v2 多模型账号健康与配额窗口监控" width="420"></picture>
    </td>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/plugins">插件商店与开放生态</a></strong><br>
      <sub>CPAMP Plugins Store、Plugin Host Bridge v1 与 CPAMC 兼容</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/plugins-zh-dark.webp"><img src="img/v2/plugins-zh-light.webp" alt="CPAMP v2 官方插件商店与第三方插件开放生态" width="420"></picture>
    </td>
  </tr>
</table>

## 快速开始

> [!CAUTION]
> **严禁将 1.x 的 `/data` 数据卷直接挂载到 v2 容器中！** 两者目录属主（`10002:10002`）与数据库结构不兼容，请使用 `bin/upgrade-cpamp-v2.sh` 完成离线预检、拷贝导入与对账迁移。

### Docker（v2 单镜像，推荐）

将 `CPAMP_PUBLIC_ORIGIN` 改为你外部实际可访问的 `http(s)://host[:port]`（多架构镜像 `linux/amd64` 与 `linux/arm64` 同步发布于 `seakee/cpamp` 与 `ghcr.io/cpamp-hq/cpamp`；`-full` / `:full` 内置 CPA `v8.1.29`，`slim` 标签 `:2.0.0` / `:latest` / `:slim` / `:2` / `:2.0` 不含内置 CPA）：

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

1. 打开 `cpamp initialize` 输出的短时有效 **Handoff** 链接，设置管理员密钥、确认独立随机管理/推理前缀、选择 **New Managed / Adopt / External**，并保存完成页一次性展示的首把 **Client API Key**。
2. 随时只读查看已保存的访问入口：`docker exec -u 10002:10002 cpamp cpamp access show`。
3. 严禁传入 `--init` 或 `--pid=host`，严禁挂载 `docker.sock`，也不要暴露内部端口（`8317`、`18319`、`9081`）。完整模式下 `/management.html` 返回 `404`。

Compose 部署（`docker-compose.yml`）、宿主机 Bind 存储（`docker-compose.bind.yml`）与 AI Agent 自动化部署指南详见 [v2 Docker 指南](https://cpamp-docs.seakee.dev/deployment/docker.html)。

<details>
<summary><strong>其他部署方式：</strong>6 平台原生安装包 · 轻量面板（<code>management.html</code>）· 1.x 稳定版</summary>

- **原生安装包（6 平台）**：[GitHub Releases](https://github.com/cpamp-hq/cpamp/releases) 提供 `linux`、`darwin`、`windows`（`amd64` / `arm64`）完整包。Linux 解压至 `/opt/cpamp` 后执行 `sudo /opt/cpamp/cpampctl install --home /opt/cpamp && sudo systemctl start cpamp.service`，再运行 `sudo env USAGE_DATA_DIR=/opt/cpamp/data /opt/cpamp/bin/cpamp initialize`；日常用 `cpampctl` / `cpampctl.ps1` 管理。在线 Slot 自更新与受管 CPA 在线升级**仅支持 Linux**，macOS/Windows 请先备份 `data.key` 与数据目录后整包替换（[v2 原生部署指南](https://cpamp-docs.seakee.dev/deployment/native.html)）。
- **轻量面板（Panel Lite）**：在 CPA 配置 `panel-github-repository: https://github.com/cpamp-hq/cpamp`，即可由 CPA `:8317/management.html` 直接托管，无需额外服务或数据库（[轻量面板指南](https://cpamp-docs.seakee.dev/deployment/cpa-panel.html)）。
- **1.x 稳定版（`maint/1.14`，仅维护）**：使用 1.x 安装脚本（`CPAMP_DRY_RUN=1` 可先只读预览，详见 [1.x 安装脚本指南](https://cpamp-docs.seakee.dev/v1/deployment/installer.html)）：

```bash
curl -fsSLO https://raw.githubusercontent.com/cpamp-hq/cpamp/maint/1.14/bin/install-cpamp.sh
bash install-cpamp.sh
```

</details>

## 架构与部署模式

| 模式 | 适用场景 | 入口与运行形态 |
| --- | --- | --- |
| **CPAMP 完整模式（v2）** *(推荐)* | 持久化历史、成本分析、健康巡检与插件开放生态 | 单容器（`:18317`）或 6 平台原生包；独立随机前缀 |
| **CPAMP 轻量面板** | 单文件 HTML 替换 CPA 原生界面，零额外服务/数据库 | 直接挂载于 CPA `:8317/management.html` |
| **官方 CPAMC** | 保持上游 [CLI Proxy API Management Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center) | 直接由 CPA `:8317/management.html` 提供 |
| **CPAMP 1.x（`maint/1.14`）** | 既有 1.x 生产环境（仅安全与维护更新） | 旧版 Manager Server `:18317/management.html` |

```mermaid
flowchart LR
  User["浏览器 / Coding Agent / SDK"] -->|":18317（唯一公开端口）"| Ingress["Ingress<br/>独立随机管理 / 推理前缀"]
  subgraph Stack["CPAMP v2 单容器 / 原生目录（PID 1: cpamp-launcher）"]
    Ingress --> Manager["Manager Server<br/>（内部 :18319）"]
    Ingress --> CPA["CPA v8 网关<br/>（内部 :8317）"]
    Manager --> CPA
    Manager --> Data[("/data 卷<br/>SQLite · data.key · 归档")]
    Sup["Runtime Supervisor<br/>（内部 :9081）"] -. 监管 .-> Manager
    Sup -. 监管 .-> CPA
  end
```

按需选择 **`-full`**（`v2.0.0` GA 及之后版本内置固定 CPA `v8.1.29`）或 **`slim`**（无 `-full` 后缀，连接外部 CPA `>= v8.0.55`）。在 **External** 模式下，模型客户端继续直连外部 CPA 地址。

在 External 模式下，运行状态页的**管理接口可达**仅表示 Manager 能访问 CPA 管理接口，不代表模型推理可用。探测失败时，页面显示**未知**，不再沿用上次成功的结果。

<details>
<summary><strong>1.x → v2 离线迁移、60 秒试用回滚与 2027-01-01 CPA <code>/v0/management</code> 退场说明</strong></summary>

- **离线 1.x → v2 迁移**：Docker 环境先不带 `--confirm` 运行 `bin/upgrade-cpamp-v2.sh` 输出只读预检计划，确认后再加 `--confirm` 执行（接管受管 1.x CPA 需附带 `--authorize-cpa-stop-import`；支持 `--rollback`，绝不改动原 1.x 数据卷）。原生环境使用 `cpampctl migrate-from-v1`（Linux 先不传 `--confirm`、macOS/Windows 先传 `--dry-run` 预检）。
- **自更新与 60 秒试用回滚**：检查独立的 `update-index-v2.json` 通道；Docker 与 Linux 原生校验 Ed25519 签名、采用 `202 Accepted` 异步激活以兼容短超时反向代理，通过 `unix.Exec` 原地切换 Slot，并在 60 秒健康守护失败时自动回滚。
- **2027-01-01 00:00 UTC 上游接口移除**：上游 CLIProxyAPI 将于 `2027-01-01 00:00 UTC` 移除 `/v0/management/*`。CPAMP v2 内置管理调用已全面迁移至 `/v8/management/*`，插件后端通过 `/v8/management/plugin-routes/*` 代理；`1.x 稳定版` 停留在 `/v0/management/*`，需在此之前锁定 CPA 版本或升级至 v2。

</details>

## 数据、隐私与安全

- **零遥测** — 无埋点 SDK、无静默回传、无需注册；外联仅发生在访问 CPA 网关或用户显式触发的操作（更新检查、OAuth、巡检、插件发布与模型价格同步）。
- **一致性 `/data` 备份** — 停机或 checkpoint 后将 `usage.sqlite`、`usage.sqlite-wal`、`usage.sqlite-shm`、`data.key` 与 `usage-archives/` 一并备份。
- **脱敏导出** — 常规 API 与 JSONL 导出仅包含脱敏失败摘要，绝不泄露上游原始响应体或原始存储 JSON。
- **插件信任边界** — 已启用插件为兼容 CPAMC 以同源渲染（请仅启用受信任插件）；Manager Server 剥离 `Set-Cookie` 与全源指令，强制 `SAMEORIGIN`/`no-referrer`/`nosniff`/Fetch Metadata 校验，并通过 `Plugin Host Bridge v1` 代发请求而不向 iframe 暴露宿主密钥。
- **授权使用边界** — CPAMP 是面向自托管场景的可观测与运维控制面，仅用于运维人员管理自身合法授权的网关实例与提供商凭证；不托管、不转售也不代转发第三方模型流量。
- **安全漏洞上报** — 请遵循 [SECURITY.md](SECURITY.md) 通过 [GitHub 私有安全通告](https://github.com/cpamp-hq/cpamp/security/advisories/new) 报告安全问题。

## 文档索引与常见问题

| 场景 | 文档入口 |
| --- | --- |
| 选择面板或部署模式 | [面板选型指南](https://cpamp-docs.seakee.dev/guide/choosing-a-panel.html) · [轻量面板](https://cpamp-docs.seakee.dev/deployment/cpa-panel.html) |
| 部署 v2（Docker / 6 平台原生） | [v2 Docker 指南](https://cpamp-docs.seakee.dev/deployment/docker.html) · [v2 原生部署指南](https://cpamp-docs.seakee.dev/deployment/native.html) |
| 升级 v2 或从 1.x 迁移 | [更新 CPAMP（v2）](https://cpamp-docs.seakee.dev/operations/update.html) · [从 CPA-Manager 迁移](https://cpamp-docs.seakee.dev/migration/from-cpa-manager.html) |
| 开发与接入第三方插件 | [第三方插件开发与 Host Bridge 指南](https://cpamp-docs.seakee.dev/reference/plugin-development.html) |
| 配置客户端、Provider 与账号 | [客户端访问](https://cpamp-docs.seakee.dev/gateway/clients.html) · [AI 提供商](https://cpamp-docs.seakee.dev/manual/ai-providers.html) · [账号管理](https://cpamp-docs.seakee.dev/manual/accounts.html) |
| 备份 `/data`、重置密钥与排错 | [备份恢复](https://cpamp-docs.seakee.dev/operations/backup.html) · [重置管理密钥](https://cpamp-docs.seakee.dev/operations/reset-admin-key.html) · [请求监控排错](https://cpamp-docs.seakee.dev/troubleshooting/request-monitoring.html) |

<details>
<summary><strong>常见问题（FAQ）</strong></summary>

- **CPAMP 会查看或保存我的模型 Prompt 内容吗？** 不会。模型路由与上游鉴权始终在 CPA / CLIProxyAPI 内完成；CPAMP 仅记录用量元数据、Token/费用账本与脱敏失败摘要，不存储 Prompt 正文。
- **轻量面板与 v2 完整模式有什么区别？** 轻量面板只替换 CPA `:8317/management.html` 的单文件界面，不新增任何进程或数据库；v2 完整模式提供单栈控制面（`:18317` 随机双前缀），具备本地 SQLite 历史监控、成本分析、定时健康巡检、配额可视与 Plugin Host Bridge。
- **支持哪些 AI 提供商？** 完整支持 CPA 覆盖的 OpenAI 兼容接口与各类主流上游提供商；配额窗口追踪覆盖具备可观测配额信号的渠道，定时健康巡检支持范围详见 [AI 提供商指南](https://cpamp-docs.seakee.dev/manual/ai-providers.html)。
- **可以连接已有 CPA `v8` 而不使用内置版本吗？** 可以。使用 `slim` 镜像（或在 `cpamp initialize` 向导中选择 **Adopt** / **External**）即可对接任意 `>= v8.0.55` 的 CPA 实例。

</details>

<details>
<summary><strong>本地开发、测试与发布流程</strong></summary>

```bash
# Web 前端 (apps/web)
npm install && npm run dev
npm run type-check && npm run lint && npm run test && npm run build

# Go 服务 (apps/manager-server, apps/ingress, apps/runtime-supervisor)
(cd apps/manager-server && go test -race ./... && go vet ./...)
(cd apps/ingress && go test ./... && go vet ./...)
(cd apps/runtime-supervisor && go test ./... && go vet ./...)

# 本地 Docker 构建（full 使用 docker-compose.yml；slim 使用 docker-compose.manager.yml）
export SOURCE_COMMIT="$(git rev-parse HEAD)"
docker compose up --build -d
```

版本化发布说明（`zh`/`en`/`ja`）、`npm run release:validate` 及 `.github/workflows/release.yml` 详见 [`docs/release.md`](docs/release.md)；用户文档源码维护在 [cpamp-hq/docs](https://github.com/cpamp-hq/docs)。

</details>

## 社区、赞助与开源协议

- **社区反馈**：[QQ 交流群](https://qm.qq.com/q/p75iBd47Xc) · [Telegram](https://t.me/cpa_mp) · [GitHub Issues](https://github.com/cpamp-hq/cpamp/issues) · [GitHub Discussions](https://github.com/cpamp-hq/cpamp/discussions)
- **赞助合作**：欢迎赞助支持 CPAMP 开发，欢迎通过邮件联系：[成为赞助商](mailto:seakee23@gmail.com?subject=CPAMP%20Sponsorship)
- **致谢**：[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)、官方 [CLI Proxy API Management Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center) 与 [Linux.do](https://linux.do/) 社区。

### 更多项目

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
      <p><strong><a href="https://github.com/seakee/MaskRail">MaskRail</a></strong> · <code>AGPL-3.0</code> · <a href="https://github.com/seakee/MaskRail">GitHub</a> · <a href="https://www.maskrail.com/">官网</a> · <a href="https://doc.maskrail.com/">文档</a></p>
      <p>本地优先的隐私与密钥脱敏工具，覆盖日志、配置、W3C HAR 抓包、截图与 PDF——零上传、内置 20 套规则包 / 116 条规则，支持 Web / CLI / MCP。推荐搭配 <strong>CPAMP</strong> 使用，在分享 Issue 或提问 AI 前先在本地完成日志、配置与截图脱敏。</p>
    </td>
  </tr>
</table>

[MIT](LICENSE) — Copyright 2026 Seakee。内置 CPA 与第三方开源许可声明随 `provenance.json`、容器 `/usr/local/share/licenses/`、原生包 `share/licenses/` 与 Web UI 许可弹窗离线分发。
