# Dual-Architecture CPA v8.1.29 Fresh Production Scoped Acceptance

- **Acceptance date:** 2026-12-17
- **CPA baseline:** official `router-for-me/CLIProxyAPI` `v8.1.29` (upstream commit `be4991ff33d6b4b9ece4d0f0016dded894f1a551`)
- **Producer commit:** `727e04f922a0aed0693f57ae37e621cf0dada646` (tree `be8c46b0fb243515b91e9af54e76784307ee1139`, immutable `git archive` size `79482880` bytes, SHA-256 `846c9665e346941186edf19f82656d0c0eee164affa72ffa077f9d1eb300ae4b`)
- **Compiled consumer implementation SHA-256:** `73a7469f2aeac980c868eac82adbd088237e1f1f86bce7dde473315577406508`
- **Runtime destination execution-chain SHA-256:** `d4d63b6042e210c76e5bbf918be0a51f30ee4713118e7eeaebd1de2ea40d4d46`
- **Superseded baseline:** dual-architecture CPA `v8.1.12` acceptance `16aca29a2613d479db10d8bab5cf97fa6fadb999203ea65ad2ae1c1d678e496b` (retired `v8.1.12` executable artifacts retained in `upgrade_adoption.go` historical lineage for both `linux/amd64` and `linux/arm64`)

## Platform Artifacts & Frozen AQ Runner Images

| Platform | Candidate ID | Official Asset | Archive SHA-256 | Executable SHA-256 (`ArtifactID`) | AQ Runner Image Digest |
| --- | --- | --- | --- | --- | --- |
| `linux/amd64` | `CPA8-8.1.29-linux-amd64-plugin` | `CLIProxyAPI_8.1.29_linux_amd64.tar.gz` | `bcc6d6e4a47312ff8cdee2e269419f80210c84b88422f53a44f6591cb7176a77` | `sha256:1f1c625f3628f093e4a2a8a9dcb3aca784646eefbd79cfa0299114a09ce0011c` | `sha256:a6286e04ac34e0cbcdc5e00303432536cf1e9d9b948509848af676049c5ac3e2` |
| `linux/arm64` | `CPA8-8.1.29-linux-arm64-plugin` | `CLIProxyAPI_8.1.29_linux_aarch64.tar.gz` | `2b2923083189a753878780e6aa58108e5436a37af9386fc0e59296f58fc603d9` | `sha256:27d3fc8772440fa0661dafcc445025ecd2c7fb8aebec75db4f94f1fcb849cd0f` | `sha256:aa816d665c376f05771ef9638cdad4d039f674c49e2f0a5b6384a9d3c21be5cc` |

## Execution Isolation & Observed Results

1. **AQ-02 hardened container suite (6 runs across `linux/amd64` & `linux/arm64`)**:
   - All 6 runs executed from immutable `git archive` commit `727e04f922a0aed0693f57ae37e621cf0dada646` inside native Linux `overlay`/`ext4` Docker-in-Docker (`docker:27.3-dind`) child containers with `--user 10001 --init --read-only --network none --cap-drop ALL --security-opt no-new-privileges --pids-limit 128 --memory 1g --cpus 2` and real Linux kernel `chmod 0400`/`0500` enforcement (`AQ04-S08-readonly` verified `EACCES`).
   - `management-r2` (`CPA8-MGMT-MIN-r1`): `91/92` PASS (`AQ02-M01-bearer` PASS, `AQ02-M11-root` PASS; only `AQ02-M22-invalid` non-pass, identical across `linux/amd64` and `linux/arm64`), `setupFailures=0`, `cleanupFailures=0`.
   - `external-safety-r3` (`CPA8-EXTERNAL-SAFETY-r1`): `50/50` PASS (`AQ03-E01-real-auth` PASS, `AQ03-E01-real-config` PASS) on both architectures.
   - `usage-stage-r4` (`CPA8-STAGE-r1`): `40/40` PASS (`AQ04-S02-legacy` PASS, `AQ04-S05-v8` PASS, `AQ04-S08-readonly` PASS, `AQ04-U01..U18` PASS) on both architectures.
2. **Real-process Go destination & adoption proofs (`linux/amd64` & `linux/arm64`)**:
   - Cross-compiled `CGO_ENABLED=0` `cpamp-runtime-supervisor`, `destination.test`, and `fresh.test` from immutable `git archive` commit `727e04f922a0aed0693f57ae37e621cf0dada646`, executed inside `--network none` Debian Bookworm containers mounting the official `v8.1.29` `cli-proxy-api` executable.
   - `TestDestinationRealCPAV8`: PASS on `linux/amd64` (1.13s) and `linux/arm64` (4.38s).
   - `TestAdoptionExactCPAV8WithSupervisor/network_existing` & `/legacy_managed`: PASS on `linux/amd64` (7.00s) and `linux/arm64` (34.39s), verifying 133 Client Keys, `cpa-auth-files:2`, `cpa-config-routing:23`, `provider-state-api-keys:5`, destination readback, SQLite reopen, lost-stage/start replay, runtime restart fencing, and byte-preserved source.

## Content-Addressed Evidence Index (50 Raw JSON Files)

### `linux/amd64`
- `CPA8-MGMT-MIN-r1`: manifest `39661a409ce20ff2acc5a29ad0b7cca8777392261a7de6f6d4a32117c0075af4`, report `f0cd9b0bb95ed280c5baa49ace638ed10aa6d27a78eeb518af8ecd0b6c0b7422`
- `CPA8-EXTERNAL-SAFETY-r1`: manifest `6e149c534777cfc046523bb443aa7b9e764d0f80cd34a84bbd1d7cf0599c9584`, report `f49295d9e69d5ba0f54595a3a8d799b3cd1a2270eca484bdd7451a6bad4431fb`
- `CPA8-STAGE-r1`: manifest `cb2fcee3a832be7be2bddd3d9b22f0fb81d64e886b88b8735aba9d785663fdc2`, report `00bbadd0fb7a6da324e024f0642859625b8d4d9f73b980aa5dd56d1b3acfbfbd`
- `CPA8-ADOPT-RESOURCE-r1` (`network_existing`): manifest `3fc5d5e8612596c44e9047bd4e6cf3a44f27169bed57b16976520053d17b2be5`, report `93b3ef7dcbdfbefbeecc1547f3e7e8c733330c3311fd30cf9b50231f7b433488`
- `CPA8-ADOPT-RESOURCE-r1` (`legacy_managed`): manifest `a0ebc55a4336fa91bf7528f09c647f9b9000a88c7fbd775824ba3e7a97a37829`, report `a87185f053b9620a5120ba7f911420dc81313d29460474142acf01a8be2e7ffa`
- `CPA8-STAGE-r1` (`legacy_transition`): manifest `b40f651cb3f7058446845a8cf4644e7b2bf5e8bf3391171e3033fce6e01d3532`, report `7aa6fa2ed09270a45942b28bb384b843dc31def006c1d7cc8fe058863a530e5e`, evidence `d4bd7bf556272d8aee09bbcf5e50a53e9a907b719f77e0e416761ae21f86ad38`

### `linux/arm64`
- `CPA8-MGMT-MIN-r1`: manifest `213b589437c7095f14f98a25119f9267aa6db7a4984e011b7c07c3d399d04266`, report `932e6aae06d663af2c1123658c9d158033cb5ce21257acbe8ea3d70f3bd51b04`
- `CPA8-EXTERNAL-SAFETY-r1`: manifest `386f7fddb7de154c7ce1199366bef8b2232516f9fdcb6fb3d1827e84d1930e18`, report `4de866f7035f0c7c4831b84317979c92738902babc02bffa2b10955f25d1f8d4`
- `CPA8-STAGE-r1`: manifest `bc2f1c33806f85dc72acbfd87f706ca707c801428bafa3a4ad30ca732fb719dd`, report `29e3a52bc0cc04917c0fb92d0919c9a414d924de81a772971928f2c63802ab2f`
- `CPA8-ADOPT-RESOURCE-r1` (`network_existing`): manifest `0316c8b53795747cb3064754581e0dd54c5e2774fef56e299fdd5a9b909880a0`, report `3a9a4b1d5b563bf07b620d4fabf1bec9e62b005e4ea9f5411bfe37bf4ae37d3c`
- `CPA8-ADOPT-RESOURCE-r1` (`legacy_managed`): manifest `58e697b05913d60d001f1c733df941dab3004318f66216b834c557496f3284ab`, report `c67423efa12718e8e440587cf8e080f2e121f674b6bb7eef748dd226ecf5c069`
- `CPA8-STAGE-r1` (`legacy_transition`): manifest `528dc18a5759796419a35d49498635798a818be8f44c6808bde385212b2e2ac1`, report `68c4dded21babc981947113250dde752323d6fce5a383d43d0d5cc7593b074da`, evidence `bed81e4b156168190ab8eef3e316deda47bd9808fd5c27e78c7e0ed43b939836`

## Scoped Boundaries

This scoped dual-architecture renewal binds only the four Phase4-03 Fresh production consumers (`new_managed`, `connect_external`, `adopt_existing`/`network_existing`, `adopt_existing`/`legacy_managed`) on `linux/amd64` and `linux/arm64` against official CPA `v8.1.29` (`be4991ff33d6b4b9ece4d0f0016dded894f1a551`). `gatewayPending` remains `true`. All previously tracked historical `v2` evidence files remain untouched.
