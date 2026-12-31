<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="logo-white.svg">
  <img src="logo.svg" alt="CPAMP (CPA Manager Plus) ロゴ" width="260">
</picture>

<h1>CPAMP — CPA Manager Plus</h1>

<p><strong>セルフホスト AI ゲートウェイ可観測性・コスト分析・運用コントロールプレーン</strong></p>

<p>
  セルフホスト <strong>CPA / CLIProxyAPI v8</strong> ゲートウェイを通過するすべてのリクエストを可視化 — ローカル SQLite リクエスト履歴とマスク済み障害診断、<code>models.dev</code> 優先のトークンコスト分析、クォータ・プロバイダー健全性監視、AES-GCM 暗号化クライアントキー管理をプロンプト非保存で提供します。
</p>

<p>
  <strong><a href="https://cpamp-demo.seakee.dev/">ライブデモ</a></strong> ·
  <strong><a href="#クイックスタート">クイックスタート</a></strong> ·
  <strong><a href="https://cpamp-docs.seakee.dev/en/">ドキュメント</a></strong> ·
  <a href="https://cpamp.seakee.dev/">公式サイト</a> ·
  <a href="https://cpamp-docs.seakee.dev/v1/en/">1.x ドキュメント</a>
</p>

<p>
  <sub>
    <a href="README.md">English</a> ·
    <a href="README_CN.md">简体中文</a> ·
    <strong>日本語</strong>
  </sub>
</p>

<p>
  <a href="https://github.com/cpamp-hq/cpamp/releases/latest"><img src="https://img.shields.io/github/v/release/cpamp-hq/cpamp?style=flat&label=Stable&logo=github&logoColor=white&labelColor=041634&color=0A5EFF" alt="安定版リリース"></a>
  <a href="https://github.com/cpamp-hq/cpamp/stargazers"><img src="https://img.shields.io/github/stars/cpamp-hq/cpamp?style=flat&label=Stars&logo=github&logoColor=white&labelColor=041634&color=2563EB" alt="GitHub Stars"></a>
  <a href="LICENSE"><img src="https://img.shields.io/github/license/cpamp-hq/cpamp?style=flat&label=License&labelColor=041634&color=0891B2" alt="MIT ライセンス"></a>
  <br>
  <a href="https://github.com/router-for-me/CLIProxyAPI"><img src="https://img.shields.io/badge/CPA%20Engine-v8%20Native-0A5EFF?style=flat&labelColor=041634" alt="CPA v8 ネイティブ対応"></a>
  <a href="#クイックスタート"><img src="https://img.shields.io/badge/Platforms-Docker%20%7C%20Linux%20%7C%20macOS%20%7C%20Windows-1294FA?style=flat&logo=docker&logoColor=white&labelColor=041634" alt="Docker・Linux・macOS・Windows 対応"></a>
  <a href="https://t.me/cpa_mp"><img src="https://img.shields.io/badge/Telegram-%40cpa__mp-06B6D4?style=flat&logo=telegram&logoColor=white&labelColor=041634" alt="Telegram コミュニティ"></a>
</p>

<br>

<a href="https://cpamp-demo.seakee.dev/">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="img/v2/hero-demo-dark.webp">
    <img src="img/v2/hero-demo-light.webp" alt="CPAMP v2 CLIProxyAPI コントロールプレーンのデモ：ダッシュボード概要、SQLite リクエスト監視、トークンコスト分析、クォータ健全性、プラグインエコシステム" width="840">
  </picture>
</a>

<sub><a href="https://cpamp-demo.seakee.dev/">v2 ライブデモ</a> および <a href="https://cpamp-demo.seakee.dev/v1/">1.x デモ</a> は架空の合成データのみを使用しており、実際の CPA インスタンスへ接続・監視することはできません。</sub>

</div>

> [!IMPORTANT]
> CPAMP v2 は GA（`v2.0.0`）として正式リリースされ、主ベースラインとなりました。GitHub `releases/latest` は v2 を指し、`seakee/cpamp` / `ghcr.io/cpamp-hq/cpamp` は **`slim`**（CPA 同梱なし）の `:2.0.0` / `:latest` / `:slim` / `:2` / `:2.0` と、**`full`**（CPA `v8.1.29` 同梱）の `:2.0.0-full` / `:full` を公開します。**1.x 安定版（`maint/1.14`）** は `2027-03-30` までの 90 日間の限定保守ウィンドウに入り、`:1` / `:1.14` は旧 1.x リポジトリ `seakee/cpa-manager-plus`（Docker Hub）および `ghcr.io/seakee/cpa-manager-plus`（GHCR）で 1.x の保守リリースを追跡します（`seakee/cpamp` ではありません）。`seakee/cpa-manager-plus` の `:latest` は 1.x のまま凍結され、v2 へは移行されません（[CPA バージョンポリシー](https://cpamp-docs.seakee.dev/en/reference/releases.html#cpa-version-policy)）。

## CPAMP v2 とは？

**モデルのルーティングは CPA が担い、CPAMP はゲートウェイ全体を可視化・運用・自己修復可能にします。** モデル実行と上流認証は常に [CPA / CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI) 内で完結し、CPAMP はプロンプト本文を読み取り・保存せず、2 つの明確な導入形態を提供します：

- **CPAMP フルモード（v2 コントロールプレーン）** — 単一スタックのローカルランタイム（`cpamp-launcher`）が Ingress（`:18317` 単一公開ポート）、Manager Server、Runtime Supervisor、ローカル SQLite 可観測性ストレージ、任意の管理対象 CPA `v8` を独立ランダム管理/推論プレフィックス下で統括します。**New Managed**・**Adopt**・**External** の CPA `v8` 構成に対応し、マルチアーキテクチャ Docker と 6 環境ネイティブパッケージを配布します。
- **CPAMP 軽量パネル（Panel Lite）** — CPA 設定に `panel-github-repository: https://github.com/cpamp-hq/cpamp` を指定するだけで、追加コンテナや DB なしに CPA `:8317/management.html` から単一 HTML の管理 UI を直接配信します。

## コア機能

- **マルチプロバイダー制御と暗号化クライアントキー** — OpenAI 互換・マルチプロバイダーの設定、構造化認証情報インポート、AES-GCM 暗号化 Client API Key を独立プレフィックス下で統合管理。
- **SQLite 永続リクエスト監視とマスク済み診断** — アカウント・キー・トレース・レイテンシ・キャッシュ単位でリアルタイム/履歴リクエストを検索し、マスク済み障害診断と JSONL インポート/エクスポートに対応。
- **トークン内訳とコスト分析** — 入力・出力・推論・キャッシュ・サービスティア・ロングコンテキスト別にコストを集計し、**`models.dev` 優先**で価格同期（LiteLLM・OpenRouter・ローカル上書きに対応）。
- **年間ストーリー（Full Web 限定）** — 上部ナビゲーションバー（および 12–1 月のダッシュボードバナー）から 9 幕のインタラクティブな年間振り返りを再生できます。トークン規模・キャッシュ節約・ピーク日・同時実行リズムを可視化し、各幕の PNG スナップショット、黒カードポスター、8 秒ハイライト動画をブラウザー内でローカル生成できます。
- **クォータ可視化・プロバイダー健全性・障害復旧** — 観測可能なプロバイダーのクォータウィンドウとリセット予測を追跡し、定期健全性チェック、レート制限クールダウン、異常対応キューを提供。元イベント参照期間では期間外アーカイブ削除のみで履歴不完全とは表示されません。
- **サードパーティプラグイン生態系と統合ネイティブ OAuth** — CPAMC プラグインの同一オリジンホストと Full Web での宣言済みルート自動転送、公式 [CPAMP Plugins Store](https://github.com/cpamp-hq/plugins-store)、任意の `schemaVersion: 1` 拡張マニフェスト、**Plugin Host Bridge v1** と `2 MiB` `/v8/management/plugin-routes/*` プロキシ、統合ネイティブ OAuth グリッドを提供。
- **テレメトリゼロのセルフホスト運用** — 単一 `/data` ボリューム、Ed25519 署名付き Slot 自己更新と 60 秒トライアル自動ロールバック（Docker / Linux ネイティブ）、上流 CPA の `2027-01-01` `/v0/management` 廃止に先駆けた `/v8/management/*` ネイティブ対応。

<table>
  <tr>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/monitoring">リクエスト監視とトレース</a></strong><br>
      <sub>SQLite リクエスト履歴、レイテンシ分布、マスク済み障害診断</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/monitoring-dark.webp"><img src="img/v2/monitoring-light.webp" alt="CPAMP v2 CLIProxyAPI リクエスト監視とマスク済み障害診断" width="420"></picture>
    </td>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/usage-analytics">トークン・コスト分析</a></strong><br>
      <sub>詳細なトークン内訳と models.dev 優先のコスト計算</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/usage-analytics-dark.webp"><img src="img/v2/usage-analytics-light.webp" alt="CPAMP v2 AI ゲートウェイのトークン利用量とコスト分析ダッシュボード" width="420"></picture>
    </td>
  </tr>
  <tr>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/accounts">アカウント・クォータ・健全性</a></strong><br>
      <sub>クォータウィンドウ、リセット予測、定期点検、プラグインドロワー</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/credential-quota-dark.webp"><img src="img/v2/credential-quota-light.webp" alt="CPAMP v2 マルチプロバイダーアカウント健全性とクォータ監視" width="420"></picture>
    </td>
    <td align="center" width="50%">
      <strong><a href="https://cpamp-demo.seakee.dev/plugins">プラグインストアと開放エコシステム</a></strong><br>
      <sub>CPAMP Plugins Store、Plugin Host Bridge v1、CPAMC 互換</sub><br><br>
      <picture><source media="(prefers-color-scheme: dark)" srcset="img/v2/plugins-dark.webp"><img src="img/v2/plugins-light.webp" alt="CPAMP v2 公式プラグインストアとサードパーティプラグインエコシステム" width="420"></picture>
    </td>
  </tr>
</table>

## クイックスタート

> [!CAUTION]
> **1.x の `/data` ボリュームを v2 コンテナへ直接マウントしないでください。** UID 所有権（`10002:10002`）およびスキーマが非互換のため、必ず `bin/upgrade-cpamp-v2.sh` によるオフライン事前検証・コピー移行・突合を使用してください。

### Docker（v2 単一イメージ・推奨）

`CPAMP_PUBLIC_ORIGIN` を外部から到達可能な `http(s)://host[:port]` に置き換えて実行します（`linux/amd64` / `linux/arm64` マルチアーキテクチャを `seakee/cpamp` / `ghcr.io/cpamp-hq/cpamp` で公開。`-full` / `:full` は CPA `v8.1.29` 同梱、`slim` タグ `:2.0.0` / `:latest` / `:slim` / `:2` / `:2.0` は非同梱）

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

1. `cpamp initialize` が出力する短命の **Handoff** URL をブラウザで開き、管理者キーと独立ランダム管理/推論プレフィックスを設定、**New Managed / Adopt / External** を選択し、完了画面に一度だけ表示される初回 **Client API Key** を保存します。
2. 保存済みアクセス URL の読み取り専用確認：`docker exec -u 10002:10002 cpamp cpamp access show`。
3. `--init`・`--pid=host` の付与、`docker.sock` のマウント、内部ポート（`8317`・`18319`・`9081`）の公開は厳禁です。フルモードでは `/management.html` は `404` を返します。

Docker Compose（`docker-compose.yml`）、ホストディレクトリ Bind ストレージ（`docker-compose.bind.yml`）、AI エージェント向け導入手順は [v2 Docker ガイド](https://cpamp-docs.seakee.dev/en/deployment/docker.html) を参照してください。

<details>
<summary><strong>その他の導入方式：</strong>6 環境ネイティブ版 · 軽量パネル（<code>management.html</code>）· 1.x 安定版</summary>

- **ネイティブパッケージ（6 環境）**：[GitHub Releases](https://github.com/cpamp-hq/cpamp/releases) で `linux`・`darwin`・`windows`（`amd64` / `arm64`）向けアーカイブを配布。Linux では `sudo /opt/cpamp/cpampctl install --home /opt/cpamp && sudo systemctl start cpamp.service` の後 `sudo env USAGE_DATA_DIR=/opt/cpamp/data /opt/cpamp/bin/cpamp initialize` を実行し、`cpampctl` / `cpampctl.ps1` で運用します。オンライン Slot 自己更新と管理対象 CPA のオンライン更新は **Linux 専用** で、macOS / Windows は `data.key` と `data/` をバックアップしアーカイブ差し替えで更新します（[v2 ネイティブガイド](https://cpamp-docs.seakee.dev/en/deployment/native.html)）。
- **軽量パネル（Panel Lite）**：CPA 設定に `panel-github-repository: https://github.com/cpamp-hq/cpamp` を設定すると、追加コンテナや DB なしで CPA `:8317/management.html` から直接配信されます（[軽量パネルガイド](https://cpamp-docs.seakee.dev/en/deployment/cpa-panel.html)）。
- **1.x 安定版（`maint/1.14`・保守のみ）**：1.x インストーラーを使用（`CPAMP_DRY_RUN=1` でプレビュー、[1.x インストーラーガイド](https://cpamp-docs.seakee.dev/v1/en/deployment/installer.html)）：

```bash
curl -fsSLO https://raw.githubusercontent.com/cpamp-hq/cpamp/maint/1.14/bin/install-cpamp.sh
bash install-cpamp.sh
```

</details>

## アーキテクチャとデプロイモード

| モード | 適している用途 | エントリとランタイム構成 |
| --- | --- | --- |
| **CPAMP フルモード（v2）** *(推奨)* | 永続履歴、コスト分析、健全性点検、プラグインエコシステム | 単一コンテナ（`:18317`）または 6 環境ネイティブ版；独立ランダムプレフィックス |
| **CPAMP 軽量パネル** | 追加サービス・DB なしで単一 HTML による UI 置換のみ | CPA `:8317/management.html` から直接配信 |
| **公式 CPAMC** | 上流 [CLI Proxy API Management Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center) UI を維持 | CPA `:8317/management.html` から直接配信 |
| **CPAMP 1.x（`maint/1.14`）** | 既存 1.x 本番環境の継続運用（保守のみ） | 旧 Manager Server `:18317/management.html` |

```mermaid
flowchart LR
  User["ブラウザ / Coding Agent / SDK"] -->|":18317（唯一の公開ポート）"| Ingress["Ingress<br/>独立ランダム管理・推論プレフィックス"]
  subgraph Stack["CPAMP v2 単一コンテナ / ネイティブホーム（PID 1: cpamp-launcher）"]
    Ingress --> Manager["Manager Server<br/>（内部 :18319）"]
    Ingress --> CPA["CPA v8 ゲートウェイ<br/>（内部 :8317）"]
    Manager --> CPA
    Manager --> Data[("/data ボリューム<br/>SQLite · data.key · アーカイブ")]
    Sup["Runtime Supervisor<br/>（内部 :9081）"] -. 監視 .-> Manager
    Sup -. 監視 .-> CPA
  end
```

**`-full`**（`v2.0.0` GA 以降は固定 CPA `v8.1.29` を同梱）または **`slim`**（`-full` なし、既存 CPA `>= v8.0.55` へ接続）を選択できます。**External** モードではモデルクライアントは引き続き外部 CPA エンドポイントへ直接接続します。

External モードの実行状態ページに表示される **Management API reachable** は、Manager が CPA 管理 API に接続できたことを示します。モデルの推論が可能かどうかは確認しません。確認に失敗した場合、前回の成功結果ではなく **Unknown** と表示します。

<details>
<summary><strong>1.x → v2 オフライン移行・60 秒トライアルロールバック・2027-01-01 CPA <code>/v0/management</code> 廃止対応</strong></summary>

- **オフライン 1.x → v2 移行**：Docker ではまず `--confirm` なしで `bin/upgrade-cpamp-v2.sh` を実行して読み取り専用の事前計画を確認し、`--confirm` 付きで実行します（管理対象 1.x CPA の取り込み時は `--authorize-cpa-stop-import` を併用、`--rollback` 対応・元の 1.x ボリュームは非破壊）。ネイティブ版では `cpampctl migrate-from-v1`（Linux は `--confirm` なし、macOS / Windows は `--dry-run`）を使用します。
- **自己更新と 60 秒トライアルロールバック**：分離された `update-index-v2.json` を参照し、Docker と Linux ネイティブでは Ed25519 署名済み Slot アーカイブを検証後、短タイムアウトのリバースプロキシにも対応する非同期アクティベーション（`202 Accepted`）と `unix.Exec` によるインプレース切替を実行し、60 秒ヘルス監視失敗時は自動ロールバック。
- **2027-01-01 00:00 UTC 上流 API 廃止**：上流 CLIProxyAPI は `2027-01-01 00:00 UTC` に `/v0/management/*` を廃止します。CPAMP v2 は組み込み管理呼び出しを `/v8/management/*` へ全面移行済みで、プラグインバックエンドも `/v8/management/plugin-routes/*` 経由でプロキシします。`1.x 安定版` は `/v0/management/*` のままのため、期日前に互換 CPA の固定または v2 移行が必要です。

</details>

## データ・プライバシー・セキュリティ

- **テレメトリゼロ** — 外部送信・分析 SDK・登録はありません。外部通信は CPA ゲートウェイとユーザー操作（更新確認・OAuth・定期点検・プラグイン取得・価格同期）のみ。
- **整合的な `/data` バックアップ** — 停止中またはチェックポイント後に `usage.sqlite`・`usage.sqlite-wal`・`usage.sqlite-shm`・`data.key`・`usage-archives/` を一式バックアップ。
- **マスク済みエクスポート** — 通常 API と JSONL エクスポートはマスク済み障害サマリーのみを返し、上流の生レスポンス本文や保存済み生 JSON は出力しません。
- **プラグイン信頼境界** — 有効化したプラグインは CPAMC 互換のため同一オリジンで描画されます（信頼できるプラグインのみ有効化）。Manager Server は `Set-Cookie` とオリジン全体ヘッダーを除去し、`SAMEORIGIN` / `no-referrer` / `nosniff` / Fetch Metadata 検査を強制しつつ、`Plugin Host Bridge v1` 経由で宿主クレデンシャルを露出せず API を仲介。
- **正当な利用範囲（Authorized Use Boundary）** — CPAMP は自身が管理・正規認可を受けたゲートウェイインスタンスとプロバイダー認証情報を運用するためのセルフホスト可観測性・運用コントロールプレーンであり、第三者向けモデルトラフィックのホスティング・再販・中継は行いません。
- **脆弱性報告** — セキュリティ上の問題は公開 Issue に記載せず、[SECURITY.md](SECURITY.md) に従い [GitHub プライベートセキュリティアドバイザリ](https://github.com/cpamp-hq/cpamp/security/advisories/new) から報告。

## ドキュメントと FAQ

| タスク | ガイド |
| --- | --- |
| パネル・デプロイモードの選択 | [CPA パネルの選び方](https://cpamp-docs.seakee.dev/en/guide/choosing-a-panel.html) · [軽量パネル](https://cpamp-docs.seakee.dev/en/deployment/cpa-panel.html) |
| v2 の導入（Docker・6 環境ネイティブ） | [v2 Docker ガイド](https://cpamp-docs.seakee.dev/en/deployment/docker.html) · [v2 ネイティブガイド](https://cpamp-docs.seakee.dev/en/deployment/native.html) |
| v2 更新・1.x からの移行 | [v2 更新ガイド](https://cpamp-docs.seakee.dev/en/operations/update.html) · [CPA-Manager からの移行](https://cpamp-docs.seakee.dev/en/migration/from-cpa-manager.html) |
| プラグイン開発と Host Bridge | [プラグイン開発・Host Bridge ガイド](https://cpamp-docs.seakee.dev/en/reference/plugin-development.html) |
| クライアント・プロバイダー・アカウント | [クライアントアクセス](https://cpamp-docs.seakee.dev/en/gateway/clients.html) · [AI プロバイダー](https://cpamp-docs.seakee.dev/en/manual/ai-providers.html) · [アカウント](https://cpamp-docs.seakee.dev/en/manual/accounts.html) |
| `/data` バックアップ・キー復旧・排障 | [バックアップ](https://cpamp-docs.seakee.dev/en/operations/backup.html) · [管理者キーリセット](https://cpamp-docs.seakee.dev/en/operations/reset-admin-key.html) · [トラブルシューティング](https://cpamp-docs.seakee.dev/en/troubleshooting/request-monitoring.html) |

<details>
<summary><strong>よくある質問（FAQ）</strong></summary>

- **CPAMP は LLM プロンプトの内容を閲覧・保存しますか？** いいえ。モデルルーティングと上流認証は CPA / CLIProxyAPI 内で完結し、CPAMP は利用メタデータ・トークン/コスト・マスク済みエラーのみ記録し、プロンプト本文は保存しません。
- **軽量パネルと v2 フルモードの違いは何ですか？** 軽量パネルは CPA `:8317/management.html` の単一 HTML 置換のみで追加サービス不要。v2 フルモードは単一スタック（独立プレフィックス付き `:18317`）で SQLite 履歴・コスト分析・健全性点検・クォータ可視化・Plugin Host Bridge を提供。
- **どの AI プロバイダーに対応していますか？** OpenAI 互換を含む CPA 対応プロバイダー全般に対応。クォータ追跡は観測信号を持つプロバイダー、定期点検は [AI プロバイダーガイド](https://cpamp-docs.seakee.dev/en/manual/ai-providers.html) 記載対象に対応。
- **同梱 CPA を使わず既存の CPA `v8` へ接続できますか？** はい。`slim` イメージ（または `cpamp initialize` の **Adopt** / **External**）で `>= v8.0.55` の既存 CPA へ接続できます。

</details>

<details>
<summary><strong>ローカル開発・テスト・リリース手順</strong></summary>

```bash
# Web フロントエンド（apps/web）
npm install && npm run dev
npm run type-check && npm run lint && npm run test && npm run build

# Go バックエンド（apps/manager-server / apps/ingress / apps/runtime-supervisor）
(cd apps/manager-server && go test -race ./... && go vet ./...)
(cd apps/ingress && go test ./... && go vet ./...)
(cd apps/runtime-supervisor && go test ./... && go vet ./...)

# ローカル Docker ビルド（full は docker-compose.yml、slim は docker-compose.manager.yml）
export SOURCE_COMMIT="$(git rev-parse HEAD)"
docker compose up --build -d
```

3 言語リリースノート（`zh`/`en`/`ja`）・`npm run release:validate`・`.github/workflows/release.yml` の公開手順は [`docs/release.md`](docs/release.md) を参照。ユーザードキュメントは [cpamp-hq/docs](https://github.com/cpamp-hq/docs) で管理されています。

</details>

## コミュニティ・スポンサー・ライセンス

- **コミュニティ・フィードバック**：[Telegram](https://t.me/cpa_mp) · [GitHub Issues](https://github.com/cpamp-hq/cpamp/issues) · [GitHub Discussions](https://github.com/cpamp-hq/cpamp/discussions)
- **スポンサー**：開発スポンサーのご相談はメールへ：[スポンサーになる](mailto:seakee23@gmail.com?subject=CPAMP%20Sponsorship)
- **謝辞**：[CLIProxyAPI](https://github.com/router-for-me/CLIProxyAPI)、公式 [CLI Proxy API Management Center](https://github.com/router-for-me/Cli-Proxy-API-Management-Center)、[Linux.do](https://linux.do/) コミュニティに感謝します。

### その他のプロジェクト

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
      <p><strong><a href="https://github.com/seakee/MaskRail">MaskRail</a></strong> · <code>AGPL-3.0</code> · <a href="https://github.com/seakee/MaskRail">GitHub</a> · <a href="https://www.maskrail.com/ja/">公式サイト</a> · <a href="https://doc.maskrail.com/">ドキュメント</a></p>
      <p>ログ・設定ファイル・W3C HAR トレース・スクリーンショット・PDF をローカル完結でマスキングできるプライバシー保護ツールキット（アップロード不要、20 パック / 116 ルール内蔵、Web / CLI / MCP 対応）。<strong>CPAMP</strong> と組み合わせることで、Issue 共有や AI への貼り付け前に機密情報を安全にマスキングできます。</p>
    </td>
  </tr>
</table>

[MIT](LICENSE) — Copyright 2026 Seakee。同梱 CPA およびサードパーティライセンス通知は、配布物内の `provenance.json`、コンテナ `/usr/local/share/licenses/`、ネイティブ版 `share/licenses/`、および Web UI フッターのオフライン「Licenses」ダイアログから確認できます。
