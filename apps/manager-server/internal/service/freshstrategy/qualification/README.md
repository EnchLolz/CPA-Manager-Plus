# Fresh production consumer record

`consumer.json` is the sole build-bound Fresh qualification authority. It is
needed because the original immutable AQ manifests describe evidence and
fixture profiles, not independently accepted Fresh production consumers. The
record references those original hashes/runner HEADs; it does not replace their
reports, create a second AQ ledger, or grant whole-profile/Beta qualification.

**All four consumers are accepted only for the exact scope and implementation pinned below.**
The accepted scope is bounded to the four Phase4-03 consumer paths.
Original r4 Stage capability remains `limited`; dedicated CI resource and
Legacy transition chains provide the separate live-process proof.
The single build-bound `consumer.json` controls authorization. No fixture, CI
job, request, environment variable or Runtime observation can change it in a
running Manager.

The current [dual-architecture CPA v8.1.29 scoped acceptance](evidence/e168a9eaf511b7499c073a86e898e8f78dbcd32c1beb2511f0a45a5cb5adac74.md)
binds the actual source and destination executions to official CPA `v8.1.29`
(`be4991ff33d6b4b9ece4d0f0016dded894f1a551`) across both `linux/amd64` and
`linux/arm64` under `consumer.json` `schemaVersion: 2`. The loader validates
both platform sets completely on every call before selecting the host platform
binding, so drift or corruption on either architecture fails closed everywhere.

Both real-process Go producers passed from immutable implementation
`426e5633d73f4c08a8539246a4e9abe2284a9714` (tree
`b7ecae675c6d517458b9699847b928316ec85560`, `git archive` size `87664640` bytes,
SHA-256 `ea8f4c1e7838bf6e388a53b8021eb09d4ac56f640c9f20dee64b0bf6e4fba64e`)
inside `--network none` Debian Bookworm containers mounting the official pinned
`v8.1.29` executables (`TestDestinationRealCPAV8`,
`TestDestinationRealCPAV8NewManaged`, and
`TestAdoptionExactCPAV8WithSupervisor` on `linux/amd64` and `linux/arm64`).
The six AQ-02 CPA `v8.1.29` profile runs (`CPA8-MGMT-MIN-r1`,
`CPA8-EXTERNAL-SAFETY-r1`, `CPA8-STAGE-r1` across `linux/amd64` and
`linux/arm64`, 24 JSON outputs executed from
`727e04f922a0aed0693f57ae37e621cf0dada646`) and all six Go producer manifests
remain unchanged and byte-verified in `evidence/`.

Each private source profile carried 133 Client Keys. Both source and destination
were actual pinned CPA `v8.1.29` processes on their respective architectures; no
pre-v8 executable was mounted or run. Readback, effective client authentication,
destination identity, Supervisor restart and preserved source state were
verified. `gatewayPending` remains true. The private `legacy_managed` class
denotes a constrained legacy-layout v0 safe read on CPA `v8.1.29`, not a
supported pre-v8 runtime or public Fresh admission.

The current consumer implementation SHA-256 is
`e75c08cc155b5edd529ee8c51929b5af3d1245bb31af430e41fe7b63bae33758`.
The independently audited 23-file Runtime execution-chain pin is
`883a714ad40a94962f58802a2cc33018c53dd2a86fa81bbb53e49c9a00e9c268`.

| Platform | Chain | Report SHA-256 | Executed source |
| --- | --- | --- | --- |
| `linux/amd64` | network resources | `cadb9d245c4192a9d0a7e0d2606c956d2b38b3417285b46c36da5aa00f6462a2` | `426e5633d73f4c08a8539246a4e9abe2284a9714` |
| `linux/amd64` | legacy-layout v8 resources | `70b06973d75b1b2c62f185dadecd6365dffb606848fa8c846d3ddb554ebe2951` | `426e5633d73f4c08a8539246a4e9abe2284a9714` |
| `linux/amd64` | legacy-managed v8 transition | `ae5deafdd05e9eec165f31e9a0207f4899f33ef8941f0726a6bf1b8430623cd9` | `426e5633d73f4c08a8539246a4e9abe2284a9714` |
| `linux/arm64` | network resources | `47e6b12a7d76a87a2a65d73425416a9b46476bc414351a40a2c6f8795cdde50c` | `426e5633d73f4c08a8539246a4e9abe2284a9714` |
| `linux/arm64` | legacy-layout v8 resources | `80eb96074e9cc17bfaf055a542fc1e6acc5783f921301f540e5531e5ad9623f3` | `426e5633d73f4c08a8539246a4e9abe2284a9714` |
| `linux/arm64` | legacy-managed v8 transition | `5d3860b2a16c54417a2900b41aea0dd94b722df1d211b2a0a5c9459286b1a69a` | `426e5633d73f4c08a8539246a4e9abe2284a9714` |

Twenty new content-addressed raw Go producer outputs (`10` per architecture;
zero shared cross-architecture digests) were byte-verified and imported
unchanged alongside the six retained Go manifests and 24 retained CPA `v8.1.29`
AQ-02 outputs. All previously tracked historical `v2` evidence files remain
untouched, including the superseded `v8.1.29`
[acceptance](evidence/03e56c7045ce28f1227a804420d58ff4cbba5d5cfc3a22cd3d753f448b9412ed.md),
earlier `v8.1.29`
[acceptance](evidence/efcdd2de1955f91bb8dcb04ceb6fb66ee4c23eea71e617ddee5fb9245617dda4.md),
superseded `v8.1.12`
[acceptance](evidence/16aca29a2613d479db10d8bab5cf97fa6fadb999203ea65ad2ae1c1d678e496b.md),
and superseded `v8.0.55`
[acceptance](evidence/50f91f00332cc9d4abb71d5451851d7ac7d6e0a6a7bd9eb9b8599e39fd203c22.md).

This scoped dual-architecture renewal does not certify public Gateway
activation, five-mode UI, SSE/WebSocket, live provider/OAuth accounts, Native
installation, architectures other than `linux/amd64` and `linux/arm64`,
non-Linux operating systems, arbitrary External topology or future CPA major
versions.


To accept a consumer, independent review must first identify the exact original
case subset and explicitly accept its applicability to that consumer's actual
implementation. Acceptance is valid only for exactly the scope this build can
enforce: `applicability` must equal the enforced target/source-transport/
destination-transport/config/mode tuple, and `limitations` must exactly equal
the closed enforced set for that consumer. Free-text, missing, extra, duplicate
or unenforced limitations make the record unqualified. A review that needs a
restriction outside this closed scope must leave the consumer pending. Review
must separately accept legacy staging transition.

### Runtime-enforced applicability

| Dimension | Enforced values |
| --- | --- |
| `target` | `exact_cpa_v8_artifact`, `bounded_v8_management_surface`, `manager_owned_exact_v8_destination` |
| `sourceTransport` | `none`, `bounded_v8_direct_safe_read`, `pinned_legacy_cpa_v8_1_29_direct_safe_read` |
| `destinationTransport` | `external_connection`, `manager_runtime_private_v1` |
| `config` | `cpa_v8`, `cpa_v8_1_29_source_to_cpa_v8_destination` |
| `mode` | `fresh_new_managed`, `fresh_connect_external`, `fresh_adopt_network_existing`, `fresh_adopt_legacy_managed` |

The enforced limitation vocabulary is `management_generation_v8`,
`exact_cpa_v8_artifact_identity`, `read_only_bounded_safe_read`,
`direct_transport_no_proxy_no_redirect`, `client_api_keys_only`,
`legacy_source_profile_cpa_v8_1_29`, `source_preserved` and `gateway_pending`,
with a fixed set per consumer. These keys map to facts the code actually checks;
they are not review prose. `client_api_keys_only` is a `legacy_managed` limitation
only: a network adoption migrates credentials, gateway configuration and the
provider sections its evidence chain authorizes.

The following evidence restrictions cannot be checked by the running Manager and
therefore cannot be represented as accepted applicability. A review that relies
on one of them must keep the consumer pending:

- target host/topology class (loopback/private/remote, IPv6, reverse proxy or
  mediation) beyond the bounded safe-read operation itself;
- TLS/CA/mTLS specifics beyond normal certificate verification;
- CPA process platform/OS/arch beyond the exact artifact bytes;
- CPA configuration semantics beyond the checked config schema;
- deployment/operational modes the Manager does not observe;
- time-bound review validity.

Only then may the reviewed record name `status: accepted`, its original profile/
case/report/manifest/runner-HEAD bindings, independent review SHA-256, explicit
accepted limitations and invalidation conditions. `implementationSha256` binds
the compiled Fresh strategy/loader/adoption source bytes and the v8 safe-read/
destination verification source
digest; changing them requires renewed acceptance. It is independent of the
original evidence execution HEADs and avoids a commit containing its own SHA.

Referenced original manifests, reports, selected sanitized traces and the
independent review must be included unchanged under
`evidence/<sha256>.json` or `evidence/<sha256>.md`. The loader verifies the
actual bytes, report-to-manifest binding, observed archive/binary hashes,
resulting Runtime ArtifactID, exact runner HEAD, profile/case/run/trace bindings
and completed passing evidence. It does not rerun AQ or infer acceptance from
those observations. Evidence unavailable in the build, malformed canonical
record bytes or any binding mismatch grants no qualification to any consumer.
Git attributes preserve these bytes on Windows.

The four consumers are independent: New Managed, External, network adoption and
legacy adoption. Accepted source qualification still grants no resource replay,
destination ownership, Gateway activation or product completion. Both adoption
consumers reference original `CPA8-STAGE-r1` limited background evidence
separately from the real-process resource proof. `adoptionEvidence` binds the
independent class-specific `CPA8-ADOPT-RESOURCE-r1` manifest and its distinct
`readCaseRef`, `replayCaseRef` and `verifyCaseRef`. Only those separately
accepted completed/supported cases authorize the bounded `Migrate` decisions and
exact destination ArtifactID. The three traces each carry a per-kind count, and
a kind is authorized only when all three name it, so one kind's evidence can
never authorize another. External safe-read or the
original r4 `limited` observations cannot substitute for any resource proof.
Legacy transition acceptance remains separate from network adoption acceptance.

Legacy transition authority is separate from source/profile evidence and is a
complete chain, not a standalone observation. An accepted
`adopt_existing`/`legacy_managed` consumer must carry a `legacyTransition`
binding with the accepted `CPA8-STAGE-r1` profile, the checked-in transition
case `fresh-legacy-managed-stage-v8-r1`, the manifest/report/implementation-head
digests and the observation digest. The loader verifies:

```
consumer binding
  -> transition manifest (case, profile, exact pinned v8 legacy-layout source, target)
  -> transition report (manifest, runner head, completed PASS result, evidence ref)
  -> transition observation (source profile, exact target, implementation digest, facts)
```

The checked-in per-platform transition manifests are content-addressed under
`evidence/b40f651cb3f7058446845a8cf4644e7b2bf5e8bf3391171e3033fce6e01d3532.json`
(`linux/amd64`) and
`evidence/528dc18a5759796419a35d49498635798a818be8f44c6808bde385212b2e2ac1.json`
(`linux/arm64`).
The per-run report and sanitized observation are generated by the exact-CPA CI
job as `fresh-legacy-transition-report.json` and
`fresh-legacy-transition.json`; acceptance must pin those exact bytes. This case
is deliberately **not** inserted into, or required from, the retained original
r4 `CPA8-STAGE-r1` report case refs. `network_existing` must not carry the field,
and only a fully validated chain sets `StagingV8TransitionQualified`; ordinary
profile evidence never does.

The accepted legacy-managed source profile is exact per platform, not a version
range: CPA `v8.1.29` (`X-CPA-VERSION: 8.1.29`), archive SHA-256
`bcc6d6e4a47312ff8cdee2e269419f80210c84b88422f53a44f6591cb7176a77` / executable
`1f1c625f3628f093e4a2a8a9dcb3aca784646eefbd79cfa0299114a09ce0011c` (`linux/amd64`)
and archive SHA-256
`2b2923083189a753878780e6aa58108e5436a37af9386fc0e59296f58fc603d9` / executable
`27d3fc8772440fa0661dafcc445025ecd2c7fb8aebec75db4f94f1fcb849cd0f` (`linux/arm64`).
The adapter checks the authenticated endpoint's version header and constrained
legacy-shaped v0 response; it does not remotely attest executable bytes. The
binary hashes identify the CI executable, not arbitrary operator-selected
servers. Missing, pre-v8 and nonmatching headers fail closed before parsing any
body. The pinned v8 source is accepted only with this version and bounded body
shape; it does not gain the network source class's wider replay authority.

Client-key adoption resources use a separate, class-specific evidence chain
instead of the retained r4 report's case refs:

```
consumer.adoptionEvidence
  -> resource manifest (CPA8-ADOPT-RESOURCE-r1, exact v8 candidate, source class)
  -> resource report (manifest, runner HEAD, artifact observation)
  -> three distinct completed/supported cases and sanitized traces:
       source-read | destination-replay | destination-verify
  -> implementation head and compiled-consumer digest
```

The retained `CPA8-STAGE-r1` report and its `AQ04-S*` case refs remain
background profile evidence. They are **not** used to prove client-key replay,
and the new resource cases are not inserted into the immutable r4 report.
The checked-in per-platform resource manifests are
`evidence/3fc5d5e8612596c44e9047bd4e6cf3a44f27169bed57b16976520053d17b2be5.json`
(`linux/amd64` network),
`evidence/a0ebc55a4336fa91bf7528f09c647f9b9000a88c7fbd775824ba3e7a97a37829.json`
(`linux/amd64` legacy),
`evidence/0316c8b53795747cb3064754581e0dd54c5e2774fef56e299fdd5a9b909880a0.json`
(`linux/arm64` network), and
`evidence/58e697b05913d60d001f1c733df941dab3004318f66216b834c557496f3284ab.json`
(`linux/arm64` legacy). CI emits per-class
`fresh-adoption-resource-{network,legacy}-{manifest,report,read,replay,verify,authority}.json`
from the real process run. Source read, destination replay, destination
verification and legacy staging transition are four separate proofs: a valid
one never grants another, and a resource chain for one source class cannot
authorize the other. Any missing/mismatched manifest, report, head, caseRef,
trace, source profile or target fails the whole record closed.

Accepted consumers also persist the bounded, non-secret
`adoptionResources` inventory discovered from the source. Every entry has
exactly one decision. A kind may be `Migrate` only when the resource chain's
three traces all name it, so `client-api-keys` and — for a `network_existing`
source — `cpa-auth-files`, `cpa-config-routing` and `provider-state-api-keys`
migrate, while the remaining sections stay explicit manual or unsupported
actions. The section item is a whole `api-keys.*` group or one of the copyable
`oauth.*` children, which are provider configuration rather than the source's
auth directory; both are gated under `provider-state-api-keys`. A `legacy_managed`
source uses a pinned CPA v8 legacy-layout safe-read profile whose accepted
evidence authorizes `client-api-keys` only; other kinds retain explicit manual
actions. Unknown upstream sections collapse to the fixed `cpa-config-unknown`
reference and never become durable upstream-controlled identities. The
inventory and its decisions are written through the existing Fresh CAS before
any destination mutation and are immutable afterwards.

**Honest status of the widened kinds (2026-10-29 waiver carried forward under `eedd3243`, `1eba18df`, `5e2c9dcc`, and `025f5175` on 2026-11-06).**
Historical acceptance `65eb659a` covered client API keys only. The network
consumer's migration of credentials, gateway configuration and provider sections
was introduced under a **maintainer waiver dated 2026-10-29** and carries
forward under the pre-Beta maintainer acceptance record
`eedd32432a0165e10d8993323500bd885a8a0d86272318e4e933874ccb6fdee5`, its
clean-source provenance re-emission addendum
`1eba18df2a5bb486e8f184ce4ba618f5d5a52097d7beb20c1a9b9d44df35e8d9`, the
superseded re-verification record
`5e2c9dcc9bf2ad453cd9c4d5312eac9a2f1e8f79d408c806e55c7b18ac9758e5`, and the
previous independent re-verification record
`025f517544f71ba83eac62b104c3ae381b454b5d07c29b7b46c86962fb562e3d`, followed by
the historical 2026-11-15 renewal
`1d9c68bc18ad51f8abf7955e9c25e9cc3262779b1b2ccd9e29eb53081c5f867c`, the
superseded CPA v8-only renewals `a8230400f8defdb46d7adb38b6be0872f7b7d337d6d69b63af56f341ad5e30a1`
and `41ab4005c260ef24064cd8fa6a7a9cee88b9a2644e77bd4c2e1f10290ba8f265`, the
superseded CPA `v8.0.55` acceptances `0368995912a8905784ac3ede6dd4900028da8737bba25f7b5e0891e01883bbd9`
and `50f91f00332cc9d4abb71d5451851d7ac7d6e0a6a7bd9eb9b8599e39fd203c22`, the
superseded dual-architecture CPA `v8.1.12` acceptance
`16aca29a2613d479db10d8bab5cf97fa6fadb999203ea65ad2ae1c1d678e496b`, the
superseded dual-architecture CPA `v8.1.29` acceptance
`efcdd2de1955f91bb8dcb04ceb6fb66ee4c23eea71e617ddee5fb9245617dda4`, and the
current dual-architecture CPA `v8.1.29` acceptance
`03e56c7045ce28f1227a804420d58ff4cbba5d5cfc3a22cd3d753f448b9412ed`, backed by
actual CPA `v8.1.29` source-read, destination-replay and verification evidence
across both `linux/amd64` and `linux/arm64`. The executor's per-item gate is what keeps the four-kind breadth of
`network_existing` honest: an item is copied only when the record's decision for
its own reference is `migrate`. The
record and the gate are computed from one pinned resolver,
`internal/service/cpa/adoption_ref.go` (its bytes and the `AdoptionUniverseDigest`
of every item-to-reference pair are part of the consumer digest):
`AdoptionItemRef(item)` classifies one item, and `AdoptionRootRefs(root)` is the
derived set every item under a discovered root carries. Discovery records a
decision for every reference in each reported root's set, so a root is no longer
one resource — `oauth` contributes `cpa-auth-files`, `provider-state-api-keys` and
`cpa-config-routing` (its refresh worker count and `providers` configuration),
shared host roots (`server`, `plugins`, `observability`) contribute both their
platform-managed host reference and `cpa-config-routing`, and the reader's
unknown catch-all (where `requests`/`multimedia`/`upstream`/`models`/`credentials`
arrive) contributes both `cpa-config-routing` and `cpa-config-unknown`.
No set contains a reference that no item under that root
produces, so an item is never recorded as manual work under one reference while
being copied under another, and the record never asks the operator to redo work
the executor never does. A source key that no copyable item carries is named in
the universe on purpose, and `TestEverySourceKeyIsCoveredByItsRoot` checks every
direct child key of every named section against that, so a key of the accepted CPA
v8 document cannot silently leave the adoption.

## Current acceptance-repair inputs

The bounded destination execution chain is pinned by
`runtime_destination_implementation.sha256`. The regression test recomputes
that digest over the Manager Runtime destination client/model and the Supervisor
destination/start/restart/recovery/private-protocol source files. The pin is part
of `consumerImplementationSHA256`, so changing that execution chain invalidates
any later accepted consumer record.

Controlled real-process CI for `legacy_managed` launches official pinned CPA
`v8.1.29` with a legacy-layout configuration. The source stays live and
byte-preserved while Fresh reads its authenticated v0 compatibility endpoint.
The existing Supervisor `StageDestination` child operation creates a separate
Manager-owned destination using the same exact v8 candidate; its ownership,
staging, readback and restart are independently verified. A class label or a
configuration echo cannot substitute for those two real processes and proofs.

Acceptance is based on the independently reviewed exact evidence bytes,
not on CI success alone. Any implementation drift invalidates the record.
