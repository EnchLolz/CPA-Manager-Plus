import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { chmodSync, mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, writeFileSync, renameSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { afterAll, beforeAll, describe, expect, it } from 'vitest';
import { generateReleaseInfo } from '../bin/release/generate-release-info.mjs';
import { verifyCandidate, verifyImage } from '../bin/release/publish-update-index.mjs';
import * as productionRendererModule from '../bin/release/render-embedded-compose.mjs';
import {
  assertCanonicalCpaArtifact,
  COMPOSE_FILENAME,
  EXPECTED_CPA_ARM64_ARTIFACT_ID,
  EXPECTED_CPA_ARM64_SHA256,
  EXPECTED_CPA_ARTIFACT_ID,
  composeYamlToRuntime12ConfigJson,
  EXPECTED_CPA_SHA256,
  PACKAGED_PATHS,
  PAIRING_FILENAME,
  PLATFORMS,
  renderEmbeddedReleaseArtifacts as publicRender,
  verifyEmbeddedReleaseArtifacts as publicVerify,
  resolveFullWebAndApiMetadata,
  renderEmbeddedComposeYaml,
  runCli as publicRunCli,
  validateCandidateEvidence as publicValidateCandidateEvidence,
  verifyOciArchiveAgainstRoleEvidence as publicVerifyOciArchiveAgainstRoleEvidence,
} from '../bin/release/render-embedded-compose.mjs';
import { expectedReleaseAssetNames } from '../bin/release/verify-published-release.mjs';
import { repository, validateInfo } from '../bin/release/update-contract.mjs';
describe('R1-1 local-only OCI candidate contracts', () => {
  it('keeps the no-push candidate builder syntactically valid', () => {
    execFileSync('bash', ['-n', 'bin/release/build-embedded-candidate.sh'], {
      cwd: new URL('..', import.meta.url),
      stdio: 'pipe',
    });
  });

  it('requires immutable platform manifests and rejects bad source, platform and byte identities', () => {
    execFileSync('python3', ['tests/embedded_candidate_contract_test.py'], {
      cwd: new URL('..', import.meta.url),
      env: { ...process.env, PYTHONDONTWRITEBYTECODE: '1' },
      stdio: 'pipe',
      timeout: 180_000,
    });
  }, 180_000);

  it('replays the strict published 1.x consumer without R1 fields or single-platform relaxation', () => {
    const tag = 'v1.14.7';
    // Captured from the real published update-channel catalog.
    const info = JSON.parse(readFileSync(new URL('./fixtures/release-v1.14.7-info.json', import.meta.url), 'utf8'));
    const sha = info.release.source_commit;
    expect(sha).toBe('64ce94e6aa1af691555429a3211e67c59c0480ad');
    expect(validateInfo(info, tag)).toBe(info);
    expect(info.schema_version).toBe(1);
    expect(info.distribution.native.assets).toHaveLength(6);
    expect(info.distribution.embedded).toBeUndefined();
    const names = expectedReleaseAssetNames(tag);
    expect(names).toHaveLength(9);
    const published = {
      tag_name: tag, draft: false, immutable: true, published_at: 'test',
      prerelease: false,
      assets: names.map((name) => ({
        name, state: 'uploaded', size: 1, digest: 'sha256:' + 'c'.repeat(64),
      })),
    };
    expect(() => verifyCandidate(published, info, sha)).not.toThrow();
    expect(() => verifyCandidate({ ...published, tag_name: 'v2.0.0' }, { ...info, release: { ...info.release, version: 'v2.0.0' } }, sha)).toThrow(/v2 Embedded/);
    const labels = {
      'org.opencontainers.image.revision': sha,
      'org.opencontainers.image.version': tag.slice(1),
      'org.opencontainers.image.source': repository,
    };
    const manifest = { digest: 'sha256:' + 'b'.repeat(64), manifests: [
      { platform: { os: 'linux', architecture: 'amd64' } },
      { platform: { os: 'linux', architecture: 'arm64' } },
    ] };
    const inspected = { manifest, image: {
      amd64: { config: { Labels: labels } },
      arm64: { config: { Labels: labels } },
    } };
    expect(verifyImage(inspected, info)).toBe(manifest.digest);
    expect(() => verifyImage(inspected, { ...info, release: { ...info.release, version: 'v2.0.0' } })).toThrow(/v2 Embedded/);
    expect(() => verifyImage({
      ...inspected, manifest: { ...manifest, manifests: [manifest.manifests[0]] },
    }, info)).toThrow();
  });
});

describe('R1-1 candidate local load contracts', () => {
  const builder = readFileSync(
    new URL('../bin/release/build-embedded-candidate.sh', import.meta.url),
    'utf8'
  );

  it('names every role and builds multi-arch OCI archives without the docker exporter', () => {
    expect(builder).toContain('--platform linux/amd64,linux/arm64');
    expect(builder).toContain(
      '--output "type=oci,name=cpamp-r1-$role:candidate,dest=$output/$role.oci.tar"'
    );
    expect(builder).toContain('--tag "cpamp-r1-$role:candidate"');
    const argsBlock = builder.slice(
      builder.indexOf('  args=('),
      builder.indexOf('  if [[ -n "$target" ]]')
    );
    expect(argsBlock).toContain('--platform linux/amd64,linux/arm64');
    expect(argsBlock).toContain('type=oci,name=cpamp-r1-$role:candidate');
    expect(argsBlock).not.toContain('type=docker');
  });

  it('refuses the docker driver and forwards the explicitly selected container builder', () => {
    expect(builder).toContain('builder_args=(--builder "$CPAMP_CANDIDATE_BUILDER")');
    expect(builder).toContain('docker buildx inspect "$CPAMP_CANDIDATE_BUILDER"');
    expect(builder).toContain("awk '/^Driver:/ {print $2; exit}'");
    expect(builder).toContain('cannot export an OCI layout');
    expect(builder).toContain('select a container builder with CPAMP_CANDIDATE_BUILDER=<name>');
    // Every role build carries the selection; the driver guard runs before it.
    expect(builder.indexOf('cannot export an OCI layout')).toBeLessThan(
      builder.indexOf('docker buildx build ${builder_args[@]+')
    );
  });

  it('keeps the load opt-in, synthesizes host-arch docker tar from verified OCI blobs, and verifies loaded id', () => {
    expect(builder).toContain('if [[ "${CPAMP_CANDIDATE_LOAD:-0}" == "1" ]]; then');
    expect(builder).toContain('docker load --input "$output/$role.docker.tar"');
    // The OCI archive is evidence only: the engine never loads it directly.
    expect(builder).not.toContain('docker load --input "$output/$role.oci.tar"');
    expect(builder).toContain(
      'actual_id="$(docker image inspect --format \'{{.Id}}\' "$reference" 2>/dev/null || true)"'
    );
    expect(builder).toContain('the build transport did not carry the reference');
    expect(builder).toContain('"$actual_id" != "$expected_id"');
    expect(builder).toContain('"images"][sys.argv[2]]["platforms"][sys.argv[3]]["imageConfigDigest"]');
    expect(builder).toContain('load-evidence.json');
  });

  it('never rebuilds, pushes or tags a substitute candidate', () => {
    expect(builder).not.toContain('--load');
    expect(builder).not.toContain('--push');
    expect(builder).not.toContain('docker push');
    expect(builder).not.toContain('skopeo');
    expect(builder).not.toMatch(/^\s*docker tag /m);
  });
});

describe('Fresh New automated smoke contracts', () => {
  const smoke = readFileSync(
    new URL('../bin/ci/fresh-new-installation.mjs', import.meta.url),
    'utf8'
  );

  it('stays syntactically valid', () => {
    execFileSync('node', ['--check', 'bin/ci/fresh-new-installation.mjs'], {
      cwd: new URL('..', import.meta.url),
      stdio: 'pipe',
    });
  });

  it('asserts the Fresh liveness transition from 503 to 200', () => {
    expect(smoke).toMatch(
      /fetch\(origin \+ '\/health'\)\)\.status,\s*503,\s*'unclaimed Manager must report \/health 503'/
    );
    expect(smoke).toMatch(/takeoverHealth[\s\S]{0,400}status,\s*200,\s*'claimed Fresh takeover/);
    expect(smoke).toContain('"service":"cpamp"');
  });

  it('drives the current Fresh setup wizard instead of a retired claim flow', () => {
    expect(smoke).toContain("getByTestId('fresh-setup-wizard')");
    expect(smoke).toContain("getByTestId('choose-new_managed')");
    expect(smoke).toContain("getByTestId('setup-execute')");
    expect(smoke).toContain("getByTestId('setup-refresh')");
    expect(smoke).toContain("getByTestId('enter-console')");
    for (const retired of [
      'bootstrap-operation-ready',
      'commit-admin-btn',
      'enable-console',
      'continue-console',
    ])
      expect(smoke).not.toContain(`getByTestId('${retired}')`);
  });

  // A smoke that drives a test id the shipped Full Web no longer renders fails
  // only against real images. Keep that drift an offline contract failure.
  it('only drives test ids the Full Web source actually renders', () => {
    const ids = [...smoke.matchAll(/getByTestId\('([a-z0-9-]+)'\)/g)].map((match) => match[1]);
    expect(ids.length).toBeGreaterThan(10);
    const files = [];
    const walk = (directory) => {
      for (const entry of readdirSync(directory, { withFileTypes: true })) {
        const path = join(directory, entry.name);
        if (entry.isDirectory()) walk(path);
        else if (/\.tsx?$/.test(entry.name) && !/\.test\.tsx?$/.test(entry.name))
          files.push(readFileSync(path, 'utf8'));
      }
    };
    walk(fileURLToPath(new URL('../apps/web/src', import.meta.url)));
    const source = files.join('\n');
    const missing = ids.filter(
      (id) => !source.includes(`'${id}'`) && !source.includes(`"${id}"`)
    );
    expect(missing).toEqual([]);
  });

  it('asserts the CPA data layer and Gateway admission as hard requirements', () => {
    expect(smoke).toContain("'/console/api/v2/cpamp/v0/management/auth-files'");
    expect(smoke).toMatch(/api-keys\/' \+ installKeyRecord\.id \+ '\/initial-install'/);
    expect(smoke).toMatch(/api-keys\/' \+ installKeyRecord\.id \+ '\/secret'/);
    expect(smoke).toContain(
      "process.env.CPAMP_SMOKE_MODEL_TARGET || 'http://cpamp-runtime:8317'"
    );
    expect(smoke).toContain("target+'/v1/models'");
    expect(smoke).toContain("target+'/v1/chat/completions'");
    expect(smoke).toContain('report.modelTarget = modelTarget');
    expect(smoke).toContain('CPAMP_SMOKE_MODEL_TARGET must be an http(s) origin');
    // The committed default Managed authority closes the pre-authority gap, so
    // the data layer keeps no tolerance that could absorb a real regression.
    expect(smoke).not.toContain('CPAMP_SMOKE_EXPECT_AUTHORITY_GAP');
    expect(smoke).not.toContain('DEFAULT AUTHORITY MISSING');
    expect(smoke).toContain(
      'cpamp/ bridge must read CPA /auth-files through the committed managed authority'
    );
    expect(smoke).toContain('Client Key initial install must observe the managed CPA');
    // The model-request check proves Client Key authentication only.
    expect(smoke).toContain(
      "'CPA authenticates the installed Client Key on a model request (non-401)'"
    );
    expect(smoke).toContain('Real Provider model success');
    // Ingress admits the installation Client Key and keeps the pre-admission
    // negative control closed; the probe origin is still reported.
    expect(smoke).toContain("parsed.port === '18317'");
    expect(smoke).toContain("'Ingress Gateway admits the installed Client Key'");
    expect(smoke).toContain("'gateway pending configuration'");
    // F5 removed the keyless window: the post-completion path is keyed, so the
    // script asserts 401 there and keeps Pending only as a genuine pre-admission
    // and post-restart negative control.
    expect(smoke).toContain("await closed('keyed');");
    expect(smoke).toContain("await closed('pending');");
    expect(smoke).toContain(
      'an admitted Gateway must still have CPA reject a missing Client Key'
    );
    // The anonymous peer may only be closed or 401.
    expect(smoke).toContain("['unreachable', '401'].includes(peerVerdict)");
  });
});

describe('Immutable v2 Embedded compose and pairing contracts', () => {
  const apiContractBytes = readFileSync(
    new URL('./fixtures/r1-embedded-api-transport.json', import.meta.url)
  );
  const apiContractSha =
    'sha256:' + createHash('sha256').update(apiContractBytes).digest('hex');
  const sourceCommit = 'a'.repeat(40);
  let fixtureDir, fixture, fixtureRenderer;
  beforeAll(async () => {
    fixtureDir = mkdtempSync(join(tmpdir(), 'cpamp-offline-oci-'));
    fixture = JSON.parse(execFileSync('python3', ['tests/embedded_renderer_fixture.py', fixtureDir], {
      cwd: new URL('..', import.meta.url), encoding: 'utf8',
    }));
    fixtureRenderer = await import(/* @vite-ignore */ pathToFileURL(fixture.module).href);
  }, 120000);
  afterAll(() => rmSync(fixtureDir, { recursive: true, force: true }));

  function makeCandidateEvidence() {
    return JSON.parse(readFileSync(join(fixtureDir, 'candidate-evidence.json'), 'utf8'));
  }
  // Synthetic positives use only the isolated test module, never the public runCli.
  function renderEmbeddedReleaseArtifacts(evidence, options = {}) {
    return fixtureRenderer.renderEmbeddedReleaseArtifacts(evidence, { evidenceDir: fixtureDir, ...options });
  }
  function verifyEmbeddedReleaseArtifacts(options) {
    return fixtureRenderer.verifyEmbeddedReleaseArtifacts({ evidenceDir: fixtureDir, ...options });
  }

  it('accepts only the exact four-field CPA artifact document, like the Python verifier', () => {
    const canonical = {
      schemaVersion: 1,
      engine: 'cpa',
      version: '8.1.29',
      artifactId: EXPECTED_CPA_ARTIFACT_ID,
    };
    expect(() =>
      assertCanonicalCpaArtifact(canonical, EXPECTED_CPA_ARTIFACT_ID, EXPECTED_CPA_ARTIFACT_ID)
    ).not.toThrow();
    for (const artifact of [
      { ...canonical, note: 'extra' },
      { schemaVersion: 1, engine: 'cpa', version: '8.1.29' },
      { ...canonical, version: '8.0.55' },
    ]) {
      expect(() =>
        assertCanonicalCpaArtifact(artifact, EXPECTED_CPA_ARTIFACT_ID, EXPECTED_CPA_ARTIFACT_ID)
      ).toThrow(/CPA artifact manifest mismatch for runtime/);
    }
  });

  it.each([
    ['v2.0.0-beta.3', '2.0.0-beta.3'],
    ['2.0.0-r1candidate', '2.0.0-r1candidate'],
  ])('renders multi-arch digest-pinned compose and Schema v2 pairing for %s', (version, baseTag) => {
    const evidence = makeCandidateEvidence();
    const { composeYaml, composeJson, pairing } = renderEmbeddedReleaseArtifacts(evidence, {
      version,
    });

    expect(composeYaml).not.toContain(':latest');
    expect(composeYaml).not.toMatch(/^\s*build\s*:/m);
    expect(composeYaml).not.toContain('CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK');
    expect(composeJson.services['cpamp'].image).toBe(
      `seakee/cpamp:${baseTag}-full@${evidence.images.full.manifestDigest}`
    );
    expect(evidence.images.slim.archiveSize).toBe(
      readFileSync(join(fixtureDir, 'slim.oci.tar')).byteLength
    );
    expect(evidence.images.full.archiveSize).toBe(
      readFileSync(join(fixtureDir, 'full.oci.tar')).byteLength
    );
    const wrongSizeEvidence = structuredClone(evidence);
    wrongSizeEvidence.images.full.archiveSize += 1;
    expect(() =>
      renderEmbeddedReleaseArtifacts(wrongSizeEvidence, { version })
    ).toThrow(/OCI archive size mismatch for full/);

    expect(pairing).toMatchObject({
      schema_version: 2,
      version,
      source_commit: sourceCommit,
      platforms: ['linux/amd64', 'linux/arm64'],
      cpa: {
        version: '8.1.29',
        artifacts: {
          'linux/amd64': { artifact_id: `sha256:${fixture.sha}` },
          'linux/arm64': { artifact_id: `sha256:${fixture.arm64Sha}` },
        },
      },
      fullweb: {
        manifest_sha256: evidence.images.full.fullWebSummary.manifestSHA256,
        index_html_sha256: evidence.images.full.fullWebSummary.indexHtmlSHA256,
        asset_count: evidence.images.full.fullWebSummary.assetCount,
      },
      api_contract: {
        sha256: apiContractSha,
        qualification: 'SOURCE_TRANSPORT_CONTRACT_ONLY_NOT_COMPLETE_WEB_API_COMPATIBILITY',
        api_suffix: '/api/v2',
        expected_path: '/phase4-test/api/v2/technical',
      },
      compose: {
        filename: COMPOSE_FILENAME,
        size: Buffer.byteLength(composeYaml, 'utf8'),
      },
      images: {
        slim: {
          tag: baseTag,
          manifest_digest: evidence.images.slim.manifestDigest,
          image_ref: `seakee/cpamp:${baseTag}@${evidence.images.slim.manifestDigest}`,
        },
        full: {
          tag: `${baseTag}-full`,
          manifest_digest: evidence.images.full.manifestDigest,
          image_ref: composeJson.services['cpamp'].image,
        },
      },
    });
    expect(pairing.platform).toBeUndefined();
    for (const role of ['slim', 'full']) {
      expect(pairing.images[role].image_config_digest).toBeUndefined();
      expect(pairing.images[role].binary_sha256).toBeUndefined();
      expect(pairing.images[role].release_provenance_sha256).toBeUndefined();
      for (const plat of PLATFORMS) {
        expect(pairing.images[role].platforms[plat]).toEqual({
          manifest_digest: evidence.images[role].platforms[plat].manifestDigest,
          image_config_digest: evidence.images[role].platforms[plat].imageConfigDigest,
          binary_sha256:
            evidence.images[role].platforms[plat].packagedFiles[PACKAGED_PATHS.binaries.manager],
          release_provenance_sha256:
            evidence.images[role].platforms[plat].packagedFiles[PACKAGED_PATHS.provenance],
        });
      }
    }
  });

  it('fails closed on :latest, tag-only references, digest mismatches, source commit drift, and tampered Web/API or compose invariants', () => {
    const evidence = makeCandidateEvidence();
    const { composeYaml, pairing } = renderEmbeddedReleaseArtifacts(evidence, {
      version: 'v2.0.0-beta.1',
    });

    // 1. :latest version or image reference
    expect(() => renderEmbeddedReleaseArtifacts(evidence, { version: 'latest' })).toThrow(
      /latest/i
    );
    expect(() =>
      renderEmbeddedReleaseArtifacts(evidence, {
        version: 'v2.0.0-beta.1',
        imageRefs: {
          full:
            'seakee/cpamp:latest@sha256:be0dee922347da5e33bf9546bb86447a7afa9973e3bc77a965908a31e43a0258',
        },
      })
    ).toThrow(/latest/i);

    // 2. Tag-only reference without @sha256:<64-hex>
    expect(() =>
      renderEmbeddedReleaseArtifacts(evidence, {
        version: 'v2.0.0-beta.1',
        imageRefs: {
          slim: 'seakee/cpamp:2.0.0-beta.1',
        },
      })
    ).toThrow(/@sha256/);

    const oldFullRef = pairing.images.full.image_ref.replace(':2.0.0-beta.1-full@', ':v2.0.0-beta.1@');
    expect(() => renderEmbeddedReleaseArtifacts(evidence, {
      version: pairing.version,
      imageRefs: { full: oldFullRef },
    })).toThrow(/full image reference tag/);
    const legacyPairing = structuredClone(pairing);
    legacyPairing.images.full.tag = legacyPairing.version;
    legacyPairing.images.full.image_ref = oldFullRef;
    expect(() => verifyEmbeddedReleaseArtifacts({
      evidence, composeText: composeYaml, pairing: legacyPairing,
    })).toThrow(/pairing image tag for full/);

    // 3. Mismatched explicit digest for any variant
    expect(() =>
      renderEmbeddedReleaseArtifacts(evidence, {
        version: 'v2.0.0-beta.1',
        digests: {
          full: 'sha256:' + '9'.repeat(64),
        },
      })
    ).toThrow(/manifest digest mismatch for full/);

    // 4. Mismatched source_commit across variants / Manager binary (both amd64 and arm64)
    for (const plat of PLATFORMS) {
      const driftedSourceEvidence = structuredClone(evidence);
      driftedSourceEvidence.images.full.platforms[plat].goBinaryIdentity.managerCompiledSourceClaim =
        '0'.repeat(40);
      expect(() => renderEmbeddedReleaseArtifacts(driftedSourceEvidence)).toThrow(
        /Manager compiled source commit/
      );
    }

    for (const role of ['slim', 'full']) {
      const driftedRoleEvidence = structuredClone(evidence);
      driftedRoleEvidence.images[role].sourceCommitClaim = '0'.repeat(40);
      expect(() => renderEmbeddedReleaseArtifacts(driftedRoleEvidence)).toThrow(
        new RegExp(`${role} sourceCommitClaim differs`)
      );
    }

    // 4b. Multi-arch Schema v2 pairing tamper checks (missing arm64, swapped CPA pins, top-level single-arch keys)
    const missingArm64Pairing = structuredClone(pairing);
    delete missingArm64Pairing.images.full.platforms['linux/arm64'];
    expect(() =>
      verifyEmbeddedReleaseArtifacts({ evidence, composeText: composeYaml, pairing: missingArm64Pairing })
    ).toThrow(/pairing images\.full\.platforms must contain exact linux\/amd64, linux\/arm64/);

    const swappedCpaPairing = structuredClone(pairing);
    swappedCpaPairing.cpa.artifacts['linux/amd64'].artifact_id = `sha256:${fixture.arm64Sha}`;
    swappedCpaPairing.cpa.artifacts['linux/arm64'].artifact_id = `sha256:${fixture.sha}`;
    expect(() =>
      verifyEmbeddedReleaseArtifacts({ evidence, composeText: composeYaml, pairing: swappedCpaPairing })
    ).toThrow(/pairing CPA pin mismatch for linux\/amd64/);

    const topLevelConfigPairing = structuredClone(pairing);
    topLevelConfigPairing.images.full.image_config_digest =
      pairing.images.full.platforms['linux/amd64'].image_config_digest;
    expect(() =>
      verifyEmbeddedReleaseArtifacts({ evidence, composeText: composeYaml, pairing: topLevelConfigPairing })
    ).toThrow(/must not contain top-level image_config_digest/);

    const singularPlatformPairing = structuredClone(pairing);
    singularPlatformPairing.platform = 'linux/amd64';
    expect(() =>
      verifyEmbeddedReleaseArtifacts({ evidence, composeText: composeYaml, pairing: singularPlatformPairing })
    ).toThrow(/must not contain singular platform field/);
    // 5. Tampered Full Web manifest or API contract digest in pairing
    const badWebPairing = structuredClone(pairing);
    badWebPairing.fullweb.manifest_sha256 = 'sha256:' + '0'.repeat(64);
    expect(() =>
      verifyEmbeddedReleaseArtifacts({
        evidence,
        composeText: composeYaml,
        pairing: badWebPairing,
      })
    ).toThrow(/fullweb manifest summary mismatch/);

    const badApiPairing = structuredClone(pairing);
    badApiPairing.api_contract.sha256 = 'sha256:' + '0'.repeat(64);
    expect(() =>
      verifyEmbeddedReleaseArtifacts({
        evidence,
        composeText: composeYaml,
        pairing: badApiPairing,
      })
    ).toThrow(/api_contract summary mismatch/);

    // 6. Compose injected with CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK, extra port, deeper-indented extra port, or unrecognized property
    const loopbackCompose = composeYaml.replace(
      "      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'",
      "      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'\n      CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK: '1'"
    );
    expect(() => composeYamlToRuntime12ConfigJson(loopbackCompose)).toThrow(
      /CPAMP_RUNTIME_CPA_LISTEN_LOOPBACK/
    );

    const shortStopGraceCompose = composeYaml.replace(
      '    stop_grace_period: 150s',
      '    stop_grace_period: 120s'
    );
    expect(() => composeYamlToRuntime12ConfigJson(shortStopGraceCompose)).toThrow(
      /stop_grace_period >= CPAMP_DRAIN_TIMEOUT \+ 60s/
    );

    const drainExceedsGraceCompose = composeYaml.replace(
      "      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'",
      "      CPAMP_DRAIN_TIMEOUT: '120s'"
    );
    expect(() => composeYamlToRuntime12ConfigJson(drainExceedsGraceCompose)).toThrow(
      /stop_grace_period >= CPAMP_DRAIN_TIMEOUT \+ 60s/
    );

    for (const validDrain of ['1.5m', '90000ms', '1m30s']) {
      const fractionalDrainCompose = composeYaml.replace(
        "      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'",
        `      CPAMP_DRAIN_TIMEOUT: '${validDrain}'`
      );
      expect(() => composeYamlToRuntime12ConfigJson(fractionalDrainCompose)).not.toThrow();
    }

    const fractionalOverBudgetCompose = composeYaml.replace(
      "      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'",
      "      CPAMP_DRAIN_TIMEOUT: '1.75m'"
    );
    expect(() => composeYamlToRuntime12ConfigJson(fractionalOverBudgetCompose)).toThrow(
      /stop_grace_period >= CPAMP_DRAIN_TIMEOUT \+ 60s/
    );

    for (const invalidDrain of ['90', 'abc', '-1s']) {
      const badDrainCompose = composeYaml.replace(
        "      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'",
        `      CPAMP_DRAIN_TIMEOUT: '${invalidDrain}'`
      );
      expect(() => composeYamlToRuntime12ConfigJson(badDrainCompose)).toThrow(
        /stop_grace_period >= CPAMP_DRAIN_TIMEOUT \+ 60s/
      );
    }
    for (const badRuntimeAddr of ['0.0.0.0:9081', '127.0.0.1:9000', '[::1]:9081', '127.0.0.2:9081', 'localhost:9081']) {
      const badRuntimeAddrCompose = composeYaml.replace(
        "      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'",
        `      CPAMP_DRAIN_TIMEOUT: '\${CPAMP_DRAIN_TIMEOUT:-90s}'\n      CPAMP_RUNTIME_ADDR: '${badRuntimeAddr}'`
      );
      expect(() => composeYamlToRuntime12ConfigJson(badRuntimeAddrCompose)).toThrow(
        /CPAMP_RUNTIME_ADDR override must stay on in-container loopback 127\.0\.0\.1:9081/
      );
    }

    for (const badCpaAddr of ['0.0.0.0:8317', '127.0.0.1:9000', '[::1]:8317', '127.0.0.2:8317', 'localhost:8317']) {
      const badCpaAddrCompose = composeYaml.replace(
        "      CPAMP_DRAIN_TIMEOUT: '${CPAMP_DRAIN_TIMEOUT:-90s}'",
        `      CPAMP_DRAIN_TIMEOUT: '\${CPAMP_DRAIN_TIMEOUT:-90s}'\n      CPAMP_RUNTIME_CPA_ADDR: '${badCpaAddr}'`
      );
      expect(() => composeYamlToRuntime12ConfigJson(badCpaAddrCompose)).toThrow(
        /CPAMP_RUNTIME_CPA_ADDR override must stay on in-container loopback 127\.0\.0\.1:8317/
      );
    }

    for (const badPid of ['host', 'service:other', 'container:other']) {
      const badPidCompose = composeYaml.replace(
        '    stop_grace_period: 150s',
        `    stop_grace_period: 150s\n    pid: '${badPid}'`
      );
      expect(() => composeYamlToRuntime12ConfigJson(badPidCompose)).toThrow(
        /cpamp must not set pid/
      );
    }

    const badInitCompose = composeYaml.replace(
      '    stop_grace_period: 150s',
      '    stop_grace_period: 150s\n    init: true'
    );
    expect(() => composeYamlToRuntime12ConfigJson(badInitCompose)).toThrow(
      /cpamp must not set init: true/
    );
    const extraPortCompose = composeYaml.replace(
      "    ports:\n      - '${CPAMP_PUBLIC_PORT:-18317}:18317'",
      "    ports:\n      - '${CPAMP_PUBLIC_PORT:-18317}:18317'\n      - '18318:18317'"
    );
    expect(() => composeYamlToRuntime12ConfigJson(extraPortCompose)).toThrow(
      /expected only cpamp 18317:18317/
    );

    const deepIndentExtraPortCompose = composeYaml.replace(
      "    ports:\n      - '${CPAMP_PUBLIC_PORT:-18317}:18317'",
      "    ports:\n        - '${CPAMP_PUBLIC_PORT:-18317}:18317'\n        - '18318:18317'"
    );
    const resyncedDeepIndentPairing = structuredClone(pairing);
    resyncedDeepIndentPairing.compose.sha256 =
      'sha256:' + createHash('sha256').update(deepIndentExtraPortCompose, 'utf8').digest('hex');
    resyncedDeepIndentPairing.compose.size = Buffer.byteLength(deepIndentExtraPortCompose, 'utf8');
    expect(() =>
      verifyEmbeddedReleaseArtifacts({
        evidence,
        composeText: deepIndentExtraPortCompose,
        pairing: resyncedDeepIndentPairing,
      })
    ).toThrow(/expected only cpamp 18317:18317/);

    const unrecognizedKeyCompose = composeYaml.replace(
      '    restart: unless-stopped\n',
      '    restart: unless-stopped\n    extra_hosts:\n      - "host.docker.internal:host-gateway"\n'
    );
    expect(() => composeYamlToRuntime12ConfigJson(unrecognizedKeyCompose)).toThrow(
      /unrecognized compose service property cpamp\.extra_hosts/
    );

    // 7. P1-2: Non-boolean quoted strings for privileged or read_only
    const quotedPrivilegedTrue = composeYaml.replace(
      '  cpamp:\n',
      '  cpamp:\n    privileged: "true"\n'
    );
    expect(() => composeYamlToRuntime12ConfigJson(quotedPrivilegedTrue)).toThrow(
      /cpamp\.privileged must be a boolean/
    );
    const quotedPrivilegedFalse = composeYaml.replace(
      '  cpamp:\n',
      '  cpamp:\n    privileged: "false"\n'
    );
    expect(() => composeYamlToRuntime12ConfigJson(quotedPrivilegedFalse)).toThrow(
      /cpamp\.privileged must be a boolean/
    );
    const quotedReadOnlyFalse = composeYaml.replace(
      '      - cpamp-data:/data',
      '      - type: volume\n        source: cpamp-data\n        target: /data\n        read_only: "false"'
    );
    expect(() => composeYamlToRuntime12ConfigJson(quotedReadOnlyFalse)).toThrow(
      /cpamp volume read_only must be a boolean/
    );
    const quotedReadOnlyTrue = composeYaml.replace(
      '      - cpamp-data:/data',
      '      - type: volume\n        source: cpamp-data\n        target: /data\n        read_only: "true"'
    );
    expect(() => composeYamlToRuntime12ConfigJson(quotedReadOnlyTrue)).toThrow(
      /cpamp volume read_only must be a boolean/
    );

    // 8. P1-3: Cross-role state volume mount on cpamp
    const crossRoleMountCompose = composeYaml.replace(
      '      - cpamp-data:/data',
      '      - cpamp-data:/data\n      - cpamp-runtime-data:/runtime-copy'
    );
    const resyncedCrossMountPairing = structuredClone(pairing);
    resyncedCrossMountPairing.compose.sha256 =
      'sha256:' + createHash('sha256').update(crossRoleMountCompose, 'utf8').digest('hex');
    resyncedCrossMountPairing.compose.size = Buffer.byteLength(crossRoleMountCompose, 'utf8');
    expect(() =>
      verifyEmbeddedReleaseArtifacts({
        evidence,
        composeText: crossRoleMountCompose,
        pairing: resyncedCrossMountPairing,
      })
    ).toThrow(/strict volume whitelist violation on cpamp/);

    // 9. P1-4 / Round-3 P2: Canonical port template verifies deterministically without reading process.env,
    // while UDP protocol, long-syntax port object, or literal different container port fail closed.
    const verifiedPort18317 = verifyEmbeddedReleaseArtifacts({
      evidence,
      composeText: composeYaml,
      pairing,
    });
    expect(verifiedPort18317.composeDoc.services['cpamp'].ports).toEqual([
      { mode: 'ingress', published: '18317', target: 18317, protocol: 'tcp' },
    ]);

    // Round-3 P1: Top-level volume overrides (name/external/driver/driver_opts/labels) fail closed
    for (const badVolBlock of [
      '  cpamp-data:\n    name: cpamp-shared-state\n',
      '  cpamp-data:\n    external: true\n',
      '  cpamp-data:\n    driver: local\n',
      '  cpamp-data:\n    driver_opts:\n      o: bind\n',
      '  cpamp-data:\n    labels:\n      env: prod\n',
    ]) {
      const badVolCompose = composeYaml.replace('  cpamp-data:\n', badVolBlock);
      expect(() => composeYamlToRuntime12ConfigJson(badVolCompose)).toThrow(
        /top-level volume cpamp-data must be a canonical empty definition/
      );
    }

    // Round-3 P1: Service mount volume sub-options fail closed
    const badSubVolCompose = composeYaml.replace(
      '      - cpamp-data:/data',
      '      - type: volume\n        source: cpamp-data\n        target: /data\n        volume:\n          nocopy: true'
    );
    expect(() => composeYamlToRuntime12ConfigJson(badSubVolCompose)).toThrow(
      /volume sub-options on cpamp mounts are forbidden/
    );
    const udpPortCompose = composeYaml.replace(
      "      - '${CPAMP_PUBLIC_PORT:-18317}:18317'",
      "      - '${CPAMP_PUBLIC_PORT:-18317}:18317/udp'"
    );
    expect(() => composeYamlToRuntime12ConfigJson(udpPortCompose)).toThrow(
      /expected only cpamp 18317:18317 via canonical/
    );

    const diffContainerPortCompose = composeYaml.replace(
      "      - '${CPAMP_PUBLIC_PORT:-18317}:18317'",
      "      - '${CPAMP_PUBLIC_PORT:-18317}:18318'"
    );
    expect(() => composeYamlToRuntime12ConfigJson(diffContainerPortCompose)).toThrow(
      /expected only cpamp 18317:18317 via canonical/
    );
    const longFormPortCompose = composeYaml.replace(
      "      - '${CPAMP_PUBLIC_PORT:-18317}:18317'",
      '      - target: 18317\n        published: "18317"\n        protocol: udp\n        host_ip: "0.0.0.0"\n        mode: host'
    );
    expect(() => composeYamlToRuntime12ConfigJson(longFormPortCompose)).toThrow(
      /long-syntax or non-string port definitions are forbidden/
    );

    // 10. P2-1: Required api_contract.contract_id and images.<role>.image_ref
    const badContractIdPairing = structuredClone(pairing);
    badContractIdPairing.api_contract.contract_id = 'forged-contract-id';
    expect(() =>
      verifyEmbeddedReleaseArtifacts({
        evidence,
        composeText: composeYaml,
        pairing: badContractIdPairing,
      })
    ).toThrow(/api_contract summary mismatch/);

    const missingImageRefPairing = structuredClone(pairing);
    delete missingImageRefPairing.images.full.image_ref;
    expect(() =>
      verifyEmbeddedReleaseArtifacts({
        evidence,
        composeText: composeYaml,
        pairing: missingImageRefPairing,
      })
    ).toThrow(/image_ref missing or mismatched for full/);
  }, 30_000);

  function officialEvidence() {
    const evidence = makeCandidateEvidence();
    evidence.officialCPA.platforms['linux/amd64'].verifiedFinalImageExecutableSHA256 =
      EXPECTED_CPA_SHA256;
    evidence.officialCPA.platforms['linux/arm64'].verifiedFinalImageExecutableSHA256 =
      EXPECTED_CPA_ARM64_SHA256;
    evidence.images.full.platforms['linux/amd64'].packagedFiles[PACKAGED_PATHS.cpaBinary] =
      EXPECTED_CPA_ARTIFACT_ID;
    evidence.images.full.platforms['linux/arm64'].packagedFiles[PACKAGED_PATHS.cpaBinary] =
      EXPECTED_CPA_ARM64_ARTIFACT_ID;
    return evidence;
  }

  it('requires both variant archives on every public release API regardless of caller options', () => {
    const evidence = officialEvidence();
    const { composeYaml, pairing } = renderEmbeddedReleaseArtifacts(makeCandidateEvidence());
    pairing.cpa.artifacts['linux/amd64'].artifact_id = EXPECTED_CPA_ARTIFACT_ID;
    pairing.cpa.artifacts['linux/arm64'].artifact_id = EXPECTED_CPA_ARM64_ARTIFACT_ID;
    for (const options of [{}, { requireOciArchives: false }]) {
      expect(() => publicRender(evidence, options)).toThrow(/missing required OCI archive for slim/);
      expect(() => resolveFullWebAndApiMetadata(evidence, options)).toThrow(/missing required OCI archive for slim/);
      expect(() => publicVerify({ evidence, composeText: composeYaml, pairing, ...options }))
        .toThrow(/missing required OCI archive for slim/);
    }
    for (const missing of ['slim', 'full']) {
      const roleOciPaths = Object.fromEntries(['slim', 'full'].map(role =>
        [role, join(fixtureDir, role === missing ? `missing-${role}.oci.tar` : `${role}.oci.tar`)]));
      const error = new RegExp(`missing required OCI archive for ${missing}`);
      expect(() => publicRender(evidence, { roleOciPaths })).toThrow(error);
      expect(() => resolveFullWebAndApiMetadata(evidence, { roleOciPaths })).toThrow(error);
      expect(() => publicVerify({ evidence, composeText: composeYaml, pairing, roleOciPaths })).toThrow(error);
    }
  });

  it('keeps the public official CPA pin immutable and exposes no pin-override or test-setter surface', async () => {
    // (a) Production module surface contract: exact allowed export list (kept in sync with tests/embedded_candidate_contract_test.py)
    const exportNames = Object.keys(productionRendererModule).sort();
    expect(exportNames).toEqual([
      'CANONICAL_INGRESS_PORT_SPEC',
      'CLI_HELP_TEXT',
      'COMPOSE_FILENAME',
      'COMPOSE_SERVICES',
      'DEFAULT_REGISTRY_PREFIX',
      'DEFAULT_REPOSITORIES',
      'EMBEDDED_VERIFIER_CONTRACT_NOTICE',
      'EXPECTED_API_CONTRACT_ID',
      'EXPECTED_API_CONTRACT_QUALIFICATION',
      'EXPECTED_API_PATH',
      'EXPECTED_API_SUFFIX',
      'EXPECTED_CPA_ARM64_ARTIFACT_ID',
      'EXPECTED_CPA_ARM64_SHA256',
      'EXPECTED_CPA_ARTIFACT_ID',
      'EXPECTED_CPA_ARTIFACT_IDS',
      'EXPECTED_CPA_SHA256',
      'EXPECTED_CPA_SHA256S',
      'EXPECTED_CPA_VERSION',
      'PACKAGED_PATHS',
      'PAIRING_FILENAME',
      'PLATFORMS',
      'PLATFORM_ARCH',
      'ROLES',
      'assertCanonicalCpaArtifact',
      'composeYamlToRuntime12ConfigJson',
      'extractFilesFromOciArchive',
      'parseEmbeddedComposeText',
      'parsePinnedImageReference',
      'renderEmbeddedComposeYaml',
      'renderEmbeddedReleaseArtifacts',
      'resolveFullWebAndApiMetadata',
      'runCli',
      'validateCandidateEvidence',
      'validateRegistryPrefix',
      'validateRuntime12ComposeDocument',
      'validateVersionTag',
      'verifyEmbeddedReleaseArtifacts',
      'verifyOciArchiveAgainstRoleEvidence',
    ]);
    expect(
      exportNames.filter(
        (name) =>
          name !== 'parsePinnedImageReference' &&
          /pin|ForTest|setExpected|activeExpected/i.test(name)
      )
    ).toEqual([]);
    expect(EXPECTED_CPA_SHA256).toBe(
      '1f1c625f3628f093e4a2a8a9dcb3aca784646eefbd79cfa0299114a09ce0011c'
    );
    expect(EXPECTED_CPA_ARTIFACT_ID).toBe(
      'sha256:1f1c625f3628f093e4a2a8a9dcb3aca784646eefbd79cfa0299114a09ce0011c'
    );
    expect(EXPECTED_CPA_ARM64_SHA256).toBe(
      '27d3fc8772440fa0661dafcc445025ecd2c7fb8aebec75db4f94f1fcb849cd0f'
    );
    expect(EXPECTED_CPA_ARM64_ARTIFACT_ID).toBe(
      'sha256:27d3fc8772440fa0661dafcc445025ecd2c7fb8aebec75db4f94f1fcb849cd0f'
    );

    // (b) After synthetic fixture rendering, every public production check still uses the constant official pin
    const syntheticEvidence = makeCandidateEvidence();
    const { composeYaml, pairing } = renderEmbeddedReleaseArtifacts(syntheticEvidence);
    const syntheticPairing = structuredClone(pairing);
    expect(syntheticPairing.cpa.artifacts['linux/amd64'].artifact_id).toBe(`sha256:${fixture.sha}`);
    expect(syntheticPairing.cpa.artifacts['linux/arm64'].artifact_id).toBe(
      `sha256:${fixture.arm64Sha}`
    );
    const fullTar = join(fixtureDir, 'full.oci.tar');
    const syntheticEvidencePath = join(fixtureDir, 'candidate-evidence.json');
    const syntheticPairingPath = join(fixtureDir, 'synthetic-pairing.json');
    const evidencePath = join(fixtureDir, 'official-evidence.json');
    const composePath = join(fixtureDir, COMPOSE_FILENAME);
    const pairingPath = join(fixtureDir, PAIRING_FILENAME);
    writeFileSync(syntheticPairingPath, JSON.stringify(syntheticPairing));

    const evidence = officialEvidence();
    pairing.cpa.artifacts['linux/amd64'].artifact_id = EXPECTED_CPA_ARTIFACT_ID;
    pairing.cpa.artifacts['linux/arm64'].artifact_id = EXPECTED_CPA_ARM64_ARTIFACT_ID;
    writeFileSync(evidencePath, JSON.stringify(evidence));
    writeFileSync(composePath, composeYaml);
    writeFileSync(pairingPath, JSON.stringify(pairing));
    const assertPublicEntriesRejectNonOfficialCpa = (mod) => {
      expect(() => mod.validateCandidateEvidence(syntheticEvidence)).toThrow(
        /officialCPA pin mismatch/
      );
      expect(() =>
        mod.resolveFullWebAndApiMetadata(syntheticEvidence, { evidenceDir: fixtureDir })
      ).toThrow(/officialCPA pin mismatch/);
      expect(() =>
        mod.renderEmbeddedReleaseArtifacts(syntheticEvidence, { evidenceDir: fixtureDir })
      ).toThrow(/officialCPA pin mismatch/);
      expect(() =>
        mod.verifyEmbeddedReleaseArtifacts({
          evidence: syntheticEvidence,
          composeText: composeYaml,
          pairing: syntheticPairing,
          evidenceDir: fixtureDir,
        })
      ).toThrow(/officialCPA pin mismatch/);
      expect(() =>
        mod.runCli([
          '--evidence',
          syntheticEvidencePath,
          '--compose-out',
          composePath,
          '--pairing-out',
          pairingPath,
        ])
      ).toThrow(/officialCPA pin mismatch/);
      expect(() =>
        mod.runCli([
          '--verify',
          '--evidence',
          syntheticEvidencePath,
          '--compose',
          composePath,
          '--pairing',
          syntheticPairingPath,
        ])
      ).toThrow(/officialCPA pin mismatch/);

      expect(() =>
        mod.verifyOciArchiveAgainstRoleEvidence(fullTar, 'full', evidence)
      ).toThrow(/official CPA v8\.1\.29 executable hash mismatch/);
      expect(() =>
        mod.resolveFullWebAndApiMetadata(evidence, { evidenceDir: fixtureDir })
      ).toThrow(/OCI archive CPA artifact manifest mismatch/);
      expect(() =>
        mod.renderEmbeddedReleaseArtifacts(evidence, { evidenceDir: fixtureDir })
      ).toThrow(/OCI archive CPA artifact manifest mismatch/);
      expect(() =>
        mod.verifyEmbeddedReleaseArtifacts({
          evidence,
          composeText: composeYaml,
          pairing,
          evidenceDir: fixtureDir,
        })
      ).toThrow(/OCI archive CPA artifact manifest mismatch/);
      expect(() =>
        mod.runCli([
          '--evidence',
          evidencePath,
          '--compose-out',
          composePath,
          '--pairing-out',
          pairingPath,
        ])
      ).toThrow(/OCI archive CPA artifact manifest mismatch/);
      expect(() =>
        mod.runCli([
          '--verify',
          '--evidence',
          evidencePath,
          '--compose',
          composePath,
          '--pairing',
          pairingPath,
        ])
      ).toThrow(/OCI archive CPA artifact manifest mismatch/);
    };
    assertPublicEntriesRejectNonOfficialCpa({
      validateCandidateEvidence: publicValidateCandidateEvidence,
      resolveFullWebAndApiMetadata,
      renderEmbeddedReleaseArtifacts: publicRender,
      verifyEmbeddedReleaseArtifacts: publicVerify,
      verifyOciArchiveAgainstRoleEvidence: publicVerifyOciArchiveAgainstRoleEvidence,
      runCli: publicRunCli,
    });

    // Fresh cache-busting import with process.env replaced by a Proxy that returns fixture.sha
    // for every key outside the explicit allowlist the module legitimately reads (`NODE_PATH`).
    const allowedEnvKeys = new Set(['NODE_PATH']);
    const originalEnvDescriptor = Object.getOwnPropertyDescriptor(process, 'env');
    const realEnv = process.env;
    const proxyEnv = new Proxy(realEnv, {
      get(target, prop, receiver) {
        if (typeof prop === 'string' && !allowedEnvKeys.has(prop)) {
          return fixture.sha;
        }
        return Reflect.get(target, prop, receiver);
      },
    });
    Object.defineProperty(process, 'env', {
      ...originalEnvDescriptor,
      value: proxyEnv,
    });
    try {
      const freshUrl = `${new URL('../bin/release/render-embedded-compose.mjs', import.meta.url).href}?env-probe=${Date.now()}`;
      const freshProductionRenderer = await import(/* @vite-ignore */ freshUrl);
      assertPublicEntriesRejectNonOfficialCpa(freshProductionRenderer);
    } finally {
      Object.defineProperty(process, 'env', originalEnvDescriptor);
    }

    const poisonedEnv = {
      ...process.env,
      CPAMP_CPA_SHA256: fixture.sha,
      EXPECTED_CPA_SHA256: fixture.sha,
      CPA_SHA: fixture.sha,
      CPA_SHA256: fixture.sha,
      CPAMP_EXPECTED_CPA_SHA256: fixture.sha,
    };
    const run = (program, args) =>
      execFileSync(program, args, {
        cwd: new URL('..', import.meta.url),
        env: poisonedEnv,
        stdio: 'pipe',
      });
    const entry = 'bin/release/render-embedded-compose.mjs';
    expect(() =>
      run(process.execPath, [
        entry,
        '--evidence',
        syntheticEvidencePath,
        '--compose-out',
        composePath,
        '--pairing-out',
        pairingPath,
      ])
    ).toThrow(/officialCPA pin mismatch/);
    expect(() =>
      run(process.execPath, [
        entry,
        '--verify',
        '--evidence',
        syntheticEvidencePath,
        '--compose',
        composePath,
        '--pairing',
        syntheticPairingPath,
      ])
    ).toThrow(/officialCPA pin mismatch/);
    expect(() =>
      run(process.execPath, [
        entry,
        '--evidence',
        evidencePath,
        '--compose-out',
        composePath,
        '--pairing-out',
        pairingPath,
      ])
    ).toThrow(/OCI archive CPA artifact manifest mismatch/);
    expect(() =>
      run(process.execPath, [
        entry,
        '--verify',
        '--evidence',
        evidencePath,
        '--compose',
        composePath,
        '--pairing',
        pairingPath,
      ])
    ).toThrow(/OCI archive CPA artifact manifest mismatch/);
    expect(() =>
      run('python3', [
        'bin/release/verify-embedded-candidate.py',
        '--evidence',
        evidencePath,
        '--verify-compose',
        composePath,
        '--verify-pairing',
        pairingPath,
      ])
    ).toThrow(/OCI archive CPA artifact manifest mismatch/);
  });

  it('rejects missing archives and malformed receipts in the isolated fixture', () => {
    const evidence = makeCandidateEvidence();
    const { composeYaml, pairing } = renderEmbeddedReleaseArtifacts(evidence);
    for (const role of ['slim', 'full']) {
      const path = join(fixtureDir, `${role}.oci.tar`);
      renameSync(path, path + '.saved');
      try {
        const error = new RegExp(`missing required OCI archive for ${role}`);
        expect(() => renderEmbeddedReleaseArtifacts(evidence)).toThrow(error);
        expect(() => verifyEmbeddedReleaseArtifacts({ evidence, composeText: composeYaml, pairing })).toThrow(error);
      } finally { renameSync(path + '.saved', path); }
    }
    for (const archive of [null, '', 'wrong.tar']) {
      const bad = structuredClone(evidence);
      bad.images.full.archive = archive;
      expect(() => renderEmbeddedReleaseArtifacts(bad)).toThrow(/invalid or missing archive filename for full/);
    }
    evidence.images.full.platforms['linux/arm64'].packagedFiles[PACKAGED_PATHS.cpaArtifact] =
      'sha256:' + '7'.repeat(64);
    expect(() => renderEmbeddedReleaseArtifacts(evidence)).toThrow(/CPA artifact manifest digest mismatch/);
    expect(() => verifyEmbeddedReleaseArtifacts({ evidence, composeText: composeYaml, pairing })).toThrow(/CPA artifact manifest digest mismatch/);
  });

  it('documents static port and Go certification boundaries in CLI help', () => {
    const help = execFileSync(process.execPath, ['bin/release/render-embedded-compose.mjs', '--help'], {
      cwd: new URL('..', import.meta.url), encoding: 'utf8',
    });
    expect(help).toContain('${CPAMP_PUBLIC_PORT:-18317}:18317');
    expect(help).toContain('CPAMP_PUBLIC_PORT=[HOST_IP:]PORT');
    expect(help).toContain('does NOT certify Go build identity');
    expect(help).toContain('verify-embedded-candidate.py');
  });

  it('keeps template verification independent of deployment host binding', () => {
    const refs = Object.fromEntries(['slim', 'full'].map(role => [role,
      `seakee/cpamp:2.0.0-beta.1${role === 'full' ? '-full' : ''}@${makeCandidateEvidence().images[role].manifestDigest}`]));
    const compose = renderEmbeddedComposeYaml(refs);
    const path = join(fixtureDir, 'port-template.yml');
    writeFileSync(path, compose);
    for (const value of [undefined, '18317', '18318', '127.0.0.1:18318']) {
      const env = { ...process.env };
      if (value === undefined) delete env.CPAMP_PUBLIC_PORT;
      else env.CPAMP_PUBLIC_PORT = value;
      const projected = execFileSync(process.execPath, ['--input-type=module', '-e',
        `import { composeYamlToRuntime12ConfigJson } from './bin/release/render-embedded-compose.mjs';
         import { readFileSync } from 'node:fs';
         console.log(JSON.stringify(composeYamlToRuntime12ConfigJson(readFileSync(process.argv[1], 'utf8'))));`, path],
        { cwd: new URL('..', import.meta.url), env, encoding: 'utf8' });
      expect(JSON.parse(projected).services['cpamp'].ports).toEqual([
        { mode: 'ingress', published: '18317', target: 18317, protocol: 'tcp' },
      ]);
    }
  });

  it('enforces explicit expectedVersion matching in verifyEmbeddedReleaseArtifacts', () => {
    const evidence = makeCandidateEvidence();
    const { composeYaml, pairing } = renderEmbeddedReleaseArtifacts(evidence, {
      version: '2.0.0-beta.1',
    });

    expect(() =>
      verifyEmbeddedReleaseArtifacts({
        evidence,
        composeText: composeYaml,
        pairing,
        expectedVersion: '2.0.0-beta.1',
      })
    ).not.toThrow();

    expect(() =>
      verifyEmbeddedReleaseArtifacts({
        evidence,
        composeText: composeYaml,
        pairing,
        expectedVersion: '2.0.0-beta.2',
      })
    ).toThrow(/pairing version \(2\.0\.0-beta\.1\) differs from expected version \(2\.0\.0-beta\.2\)/);
  });

  it('publishes multi-arch OCI indices via skopeo copy --all and rejects non-v2 or single-arch pairings', () => {
    const evidence = makeCandidateEvidence();
    const { pairing } = renderEmbeddedReleaseArtifacts(evidence, { version: '2.0.0-beta.3' });
    const workDir = mkdtempSync(join(tmpdir(), 'cpamp-oci-publish-test-'));
    try {
      const candDir = join(workDir, 'v2-embedded-candidate');
      const fakeBin = join(workDir, 'fakebin');
      const logFile = join(workDir, 'skopeo.log');
      const stateDir = join(workDir, 'state');
      mkdirSync(candDir, { recursive: true });
      mkdirSync(fakeBin, { recursive: true });
      mkdirSync(stateDir, { recursive: true });
      writeFileSync(join(candDir, 'slim.oci.tar'), 'slim-archive');
      writeFileSync(join(candDir, 'full.oci.tar'), 'full-archive');

      const slimIndexBytes = JSON.stringify({ role: 'slim', multiarch: true });
      const fullIndexBytes = JSON.stringify({ role: 'full', multiarch: true });
      const slimDigest = 'sha256:' + createHash('sha256').update(slimIndexBytes).digest('hex');
      const fullDigest = 'sha256:' + createHash('sha256').update(fullIndexBytes).digest('hex');
      const testPairing = structuredClone(pairing);
      testPairing.images.slim.manifest_digest = slimDigest;
      testPairing.images.slim.image_ref = `seakee/cpamp:2.0.0-beta.3@${slimDigest}`;
      testPairing.images.full.manifest_digest = fullDigest;
      testPairing.images.full.image_ref = `seakee/cpamp:2.0.0-beta.3-full@${fullDigest}`;
      const pairingRaw = JSON.stringify(testPairing);
      const pairingDigest = 'sha256:' + createHash('sha256').update(pairingRaw).digest('hex');
      writeFileSync(join(candDir, 'embedded-release-pairing.json'), pairingRaw);
      writeFileSync(join(workDir, 'published-pairing.json'), pairingRaw);

      const skopeoScript = `#!/usr/bin/env python3
import hashlib, json, os, pathlib, sys
args = sys.argv[1:]
if args == ["--version"]:
    print("skopeo version 1.15.0")
    sys.exit(0)
assert "--override-os" not in args and "--override-arch" not in args, f"unexpected arch override: {args}"
with open(os.environ["FAKE_SKOPEO_LOG"], "a", encoding="utf-8") as log:
    log.write(json.dumps(args) + "\\n")
state = pathlib.Path(os.environ["FAKE_SKOPEO_STATE"])
if args[0] == "inspect":
    ref = args[-1]
    if ref == "docker://docker.io/seakee/cpa-manager-plus:latest":
        sys.stdout.write('{"legacy":"latest"}')
        sys.exit(0)
    key = hashlib.sha256(ref.encode()).hexdigest()
    path = state / key
    if not path.exists():
        sys.stderr.write("manifest unknown\\n")
        sys.exit(1)
    sys.stdout.write(path.read_text(encoding="utf-8"))
    sys.exit(0)
if args[0] == "copy":
    assert "--all" in args, f"skopeo copy must pass --all: {args}"
    assert "--preserve-digests" in args, f"skopeo copy must pass --preserve-digests: {args}"
    src, dst = args[-2], args[-1]
    if src.endswith("slim.oci.tar"):
        payload = os.environ["FAKE_SLIM_INDEX"]
    elif src.endswith("full.oci.tar"):
        payload = os.environ["FAKE_FULL_INDEX"]
    else:
        payload = os.environ["FAKE_SLIM_INDEX"] if os.environ["FAKE_SLIM_DIGEST"] in src else os.environ["FAKE_FULL_INDEX"]
    (state / hashlib.sha256(dst.encode()).hexdigest()).write_text(payload, encoding="utf-8")
    sys.exit(0)
sys.exit(2)
`;
      const curlScript = `#!/usr/bin/env python3
import json, os, pathlib, sys
url = sys.argv[-1]
if "update-index-v2.json" in url:
    sys.stdout.write(json.dumps({"channels": {"beta": {"version": "v2.0.0-beta.3"}}}))
elif "releases/tags/v2.0.0-beta.3" in url:
    sys.stdout.write(json.dumps({
        "tag_name": "v2.0.0-beta.3",
        "draft": False,
        "prerelease": True,
        "published_at": "2026-12-03T00:00:00Z",
        "assets": [{
            "name": "embedded-release-pairing.json",
            "state": "uploaded",
            "id": 101,
            "digest": os.environ["FAKE_PAIRING_DIGEST"],
        }],
    }))
elif "releases/assets/101" in url:
    sys.stdout.write(pathlib.Path(os.environ["FAKE_PAIRING_PATH"]).read_text(encoding="utf-8"))
else:
    sys.exit(1)
`;
      writeFileSync(join(fakeBin, 'skopeo'), skopeoScript);
      chmodSync(join(fakeBin, 'skopeo'), 0o755);
      writeFileSync(join(fakeBin, 'curl'), curlScript);
      chmodSync(join(fakeBin, 'curl'), 0o755);

      const baseEnv = {
        ...process.env,
        PATH: `${fakeBin}:${process.env.PATH ?? ''}`,
        RUNNER_TEMP: workDir,
        RELEASE_TAG: 'v2.0.0-beta.3',
        VERSION_TAG: '2.0.0-beta.3',
        GITHUB_SHA: sourceCommit,
        GITHUB_API_URL: 'https://api.github.invalid',
        GITHUB_REPOSITORY: 'cpamp-hq/cpamp',
        DOCKERHUB_USERNAME: 'seakee',
        DOCKERHUB_TOKEN: 'dh-token',
        GHCR_USERNAME: 'cpamp-hq',
        GHCR_TOKEN: 'gh-token',
        FAKE_SKOPEO_LOG: logFile,
        FAKE_SKOPEO_STATE: stateDir,
        FAKE_SLIM_INDEX: slimIndexBytes,
        FAKE_FULL_INDEX: fullIndexBytes,
        FAKE_SLIM_DIGEST: slimDigest,
        FAKE_FULL_DIGEST: fullDigest,
        FAKE_PAIRING_DIGEST: pairingDigest,
        FAKE_PAIRING_PATH: join(workDir, 'published-pairing.json'),
      };

      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'publish' },
        stdio: 'pipe',
      });
      // Idempotent zero-write rerun must also succeed under Bash 3.2 (empty writes array)
      execFileSync('/bin/bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'publish' },
        stdio: 'pipe',
      });
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'aliases' },
        stdio: 'pipe',
      });
      const calls = readFileSync(logFile, 'utf8')
        .trim()
        .split('\n')
        .map((line) => JSON.parse(line));
      const copyCalls = calls.filter((c) => c[0] === 'copy');
      expect(copyCalls).toHaveLength(12); // 6 immutable tags + 6 beta aliases
      for (const call of copyCalls) {
        expect(call).toContain('--all');
        expect(call).toContain('--preserve-digests');
      }

      // Reject missing arm64 platform, Schema v1 pairing, or missing per-platform arm64 digest
      for (const mutate of [
        (p) => { p.platforms = ['linux/amd64']; },
        (p) => { p.schema_version = 1; },
        (p) => { delete p.images.full.platforms['linux/arm64']; },
      ]) {
        const badPairing = structuredClone(testPairing);
        mutate(badPairing);
        writeFileSync(join(candDir, 'embedded-release-pairing.json'), JSON.stringify(badPairing));
        expect(() =>
          execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
            cwd: new URL('..', import.meta.url),
            env: { ...baseEnv, REGISTRY_OPERATION: 'publish' },
            stdio: 'pipe',
          })
        ).toThrow();
      }
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }, 30_000);

  it('recovers immutable v2 Beta OCI tags without rebuilding over published tags and verifies exact tags before reconciling aliases', () => {
    const workDir = mkdtempSync(join(tmpdir(), 'cpamp-oci-recover-'));
    const fakeBin = join(workDir, 'bin');
    const runnerTemp = join(workDir, 'tmp');
    const candDir = join(runnerTemp, 'v2-embedded-candidate');
    const stateFile = join(workDir, 'registry.json');
    const logFile = join(workDir, 'skopeo.log');
    const curlLogFile = join(workDir, 'curl.log');
    const statusFile = join(workDir, 'oci-status.txt');
    mkdirSync(fakeBin, { recursive: true });
    mkdirSync(candDir, { recursive: true });
    writeFileSync(curlLogFile, '');
    const slimIndex = '{"mediaType":"application/vnd.oci.image.index.v1+json","role":"slim","v":"2.0.0-beta.5"}';
    const fullIndex = '{"mediaType":"application/vnd.oci.image.index.v1+json","role":"full","v":"2.0.0-beta.5"}';
    const slimDigest = 'sha256:' + createHash('sha256').update(slimIndex).digest('hex');
    const fullDigest = 'sha256:' + createHash('sha256').update(fullIndex).digest('hex');
    const releaseSha = 'e'.repeat(40);
    const testPairing = {
      schema_version: 2,
      version: '2.0.0-beta.5',
      source_commit: releaseSha,
      platforms: ['linux/amd64', 'linux/arm64'],
      images: {
        slim: {
          manifest_digest: slimDigest,
          platforms: {
            'linux/amd64': { manifest_digest: 'sha256:' + '5'.repeat(64) },
            'linux/arm64': { manifest_digest: 'sha256:' + '6'.repeat(64) },
          },
        },
        full: {
          manifest_digest: fullDigest,
          platforms: {
            'linux/amd64': { manifest_digest: 'sha256:' + '7'.repeat(64) },
            'linux/arm64': { manifest_digest: 'sha256:' + '8'.repeat(64) },
          },
        },
      },
    };
    const pairingPath = join(candDir, 'embedded-release-pairing.json');
    const publishedPairingPath = join(workDir, 'published-pairing.json');
    const pairingJson = JSON.stringify(testPairing);
    const pairingSha = 'sha256:' + createHash('sha256').update(pairingJson).digest('hex');
    writeFileSync(pairingPath, pairingJson);
    writeFileSync(publishedPairingPath, pairingJson);

    writeFileSync(
      join(fakeBin, 'skopeo'),
      `#!/usr/bin/env python3
import json, os, pathlib, sys
args = sys.argv[1:]
if args == ["--version"]:
    print("skopeo version 1.15.0")
    sys.exit(0)
state_path = os.environ["FAKE_SKOPEO_STATE"]
log_path = os.environ["FAKE_SKOPEO_LOG"]
state = json.loads(open(state_path, encoding="utf-8").read())
with open(log_path, "a", encoding="utf-8") as f:
    f.write(json.dumps(args) + "\\n")
def read_local_manifest(ref):
    if ref.startswith("oci:"):
        layout_dir = pathlib.Path(ref[len("oci:"):])
        return (layout_dir / "manifest.json").read_text(encoding="utf-8")
    if ref.startswith("oci-archive:"):
        return pathlib.Path(ref[len("oci-archive:"):]).read_text(encoding="utf-8")
    return None
if args[0] == "inspect":
    raw_ref = args[-1]
    local_payload = read_local_manifest(raw_ref)
    if local_payload is not None:
        sys.stdout.write(local_payload)
        sys.exit(0)
    ref = raw_ref.replace("docker://", "")
    if ref == "docker.io/seakee/cpa-manager-plus:latest":
        sys.stdout.write('{"legacy":"latest"}')
        sys.exit(0)
    if ref not in state:
        sys.stderr.write("manifest unknown\\n")
        sys.exit(1)
    sys.stdout.write(state[ref])
    sys.exit(0)
elif args[0] == "copy":
    assert "--all" in args and "--preserve-digests" in args
    src, dst = args[-2], args[-1].replace("docker://", "")
    local_payload = read_local_manifest(src)
    if local_payload is not None:
        payload = local_payload
    elif src.startswith("docker://") and "@" in src:
        digest = src.split("@", 1)[1]
        payload = os.environ["FAKE_SLIM_INDEX"] if digest == os.environ["FAKE_SLIM_DIGEST"] else os.environ["FAKE_FULL_INDEX"]
    else:
        sys.stderr.write(f"unexpected non-digest recovery copy source: {src}\\n")
        sys.exit(1)
    if os.environ.get("FAKE_CORRUPT_DST") == dst:
        payload = '{"corrupted":true}'
    state[dst] = payload
    open(state_path, "w", encoding="utf-8").write(json.dumps(state))
    sys.exit(0)
sys.exit(1)
`,
      { mode: 0o755 }
    );
    writeFileSync(
      join(fakeBin, 'curl'),
      `#!/usr/bin/env python3
import json, os, pathlib, sys
url = sys.argv[-1]
with open(os.environ["FAKE_CURL_LOG"], "a", encoding="utf-8") as f:
    f.write(url + "\\n")
if "update-index-v2.json" in url:
    active_beta = os.environ.get("FAKE_ACTIVE_BETA", "v2.0.0-beta.5")
    active_stable = os.environ.get("FAKE_ACTIVE_STABLE", "")
    channels = {"beta": {"version": active_beta}}
    if active_stable:
        channels["stable"] = {"version": active_stable}
    sys.stdout.write(json.dumps({"channels": channels}))
elif "releases/tags/v2.0.0-beta.5" in url:
    sys.stdout.write(json.dumps({
        "tag_name": "v2.0.0-beta.5",
        "draft": False,
        "prerelease": True,
        "published_at": "2026-12-03T00:00:00Z",
        "assets": [{
            "name": "embedded-release-pairing.json",
            "state": "uploaded",
            "id": 201,
            "digest": os.environ["FAKE_PAIRING_DIGEST"],
        }],
    }))
elif "releases/tags/v2.0.0" in url or "releases/tags/v2.1.3" in url:
    tag = url.rsplit("/", 1)[-1]
    sys.stdout.write(json.dumps({
        "tag_name": tag,
        "draft": False,
        "prerelease": os.environ.get("FAKE_STABLE_PRERELEASE", "false") == "true",
        "published_at": "2026-12-22T00:00:00Z",
        "assets": [{
            "name": "embedded-release-pairing.json",
            "state": "uploaded",
            "id": 202,
            "digest": os.environ["FAKE_STABLE_PAIRING_DIGEST"],
        }],
    }))
elif "releases/assets/201" in url:
    sys.stdout.write(pathlib.Path(os.environ["FAKE_PAIRING_PATH"]).read_text(encoding="utf-8"))
elif "releases/assets/202" in url:
    sys.stdout.write(pathlib.Path(os.environ["FAKE_STABLE_PAIRING_PATH"]).read_text(encoding="utf-8"))
else:
    sys.exit(1)
`,
      { mode: 0o755 }
    );

    const baseEnv = {
      ...process.env,
      PATH: `${fakeBin}:${process.env.PATH}`,
      FAKE_SKOPEO_STATE: stateFile,
      FAKE_SKOPEO_LOG: logFile,
      FAKE_SLIM_INDEX: slimIndex,
      FAKE_FULL_INDEX: fullIndex,
      FAKE_SLIM_DIGEST: slimDigest,
      FAKE_FULL_DIGEST: fullDigest,
      FAKE_PAIRING_PATH: publishedPairingPath,
      FAKE_PAIRING_DIGEST: pairingSha,
      FAKE_CURL_LOG: curlLogFile,
      RELEASE_TAG: 'v2.0.0-beta.5',
      VERSION_TAG: '2.0.0-beta.5',
      GITHUB_SHA: releaseSha,
      GITHUB_API_URL: 'https://api.test',
      GITHUB_REPOSITORY: 'cpamp-hq/cpamp',
      RUNNER_TEMP: runnerTemp,
      GHCR_USERNAME: 'actor',
      GHCR_TOKEN: 'token',
      DOCKERHUB_USERNAME: 'user',
      DOCKERHUB_TOKEN: 'pass',
      OCI_RECOVERY_STATUS_FILE: statusFile,
    };

    const resetState = (entries) => {
      writeFileSync(stateFile, JSON.stringify(entries));
      writeFileSync(logFile, '');
    };
    const readCopyCalls = () =>
      readFileSync(logFile, 'utf8')
        .trim()
        .split('\n')
        .filter(Boolean)
        .map((line) => JSON.parse(line))
        .filter((call) => call[0] === 'copy');
    const readApiCalls = () =>
      readFileSync(curlLogFile, 'utf8')
        .trim()
        .split('\n')
        .filter(Boolean);

    try {
      // 1) Partial publish (GHCR has slim + full, DockerHub missing) recovers ONLY missing 4 tags by digest, zero .oci.tar needed!
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5': slimIndex,
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5-full': fullIndex,
      });
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'recover' },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('recovered_by_digest');
      expect(readCopyCalls()).toHaveLength(4);

      // 2) All 6 exact tags already published -> recover reuses with zero writes!
      writeFileSync(logFile, '');
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'recover' },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('reused');
      expect(readCopyCalls()).toHaveLength(0);

      // 3) --reconcile-beta-aliases verifies all 6 exact tags before moving floating aliases.
      writeFileSync(logFile, '');
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-beta-aliases'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: '' },
        stdio: 'pipe',
      });
      expect(readCopyCalls()).toHaveLength(6);

      // 4) --reconcile-beta-aliases fails closed BEFORE writing any alias when an exact target tag is missing.
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5': slimIndex,
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5-full': fullIndex,
      });
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-beta-aliases'], {
          cwd: new URL('..', import.meta.url),
          env: { ...baseEnv, REGISTRY_OPERATION: '' },
          stdio: 'pipe',
        })
      ).toThrow();
      expect(readCopyCalls()).toHaveLength(0);

      // 5) T02 / F05 / T07: Single-role partial publish (slim exists, full missing everywhere) WITHOUT verified local OCI layout fails closed citing minimum recovery contract and issues zero copies.
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5': slimIndex,
      });
      let missingFullErr = '';
      try {
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
          cwd: new URL('..', import.meta.url),
          env: { ...baseEnv, REGISTRY_OPERATION: 'recover', ALLOW_REBUILD_WHEN_ALL_ABSENT: 'true' },
          stdio: 'pipe',
        });
      } catch (err) {
        missingFullErr = String(err.stderr ?? err.message);
      }
      expect(missingFullErr).toContain('embedded-oci-full-v2.0.0-beta.5');
      expect(missingFullErr).toContain('minimum v2 Beta recovery contract');
      expect(readCopyCalls()).toHaveLength(0);

      // 5b) T02 / F02: Single-role partial publish recovers missing full role from verified local OCI layout directory (oci:<dir>) WITHOUT rebuilding or touching already-published GHCR slim!
      const fullOciDir = join(workDir, 'oci-layout-full');
      mkdirSync(fullOciDir, { recursive: true });
      writeFileSync(join(fullOciDir, 'oci-layout'), '{"imageLayoutVersion":"1.0.0"}');
      writeFileSync(join(fullOciDir, 'index.json'), '{"schemaVersion":2}');
      writeFileSync(join(fullOciDir, 'manifest.json'), fullIndex);
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5': slimIndex,
      });
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'recover', FULL_OCI_LAYOUT: fullOciDir },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('recovered_from_oci_archive');
      const singleRoleCopies = readCopyCalls();
      expect(singleRoleCopies).toHaveLength(5);
      expect(singleRoleCopies.some((c) => c.at(-1) === 'docker://ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5')).toBe(false);
      expect(
        singleRoleCopies.filter((c) => c.at(-2) === `oci:${fullOciDir}`)
      ).toHaveLength(3);
      expect(
        singleRoleCopies.filter((c) => c.at(-2) === `docker://ghcr.io/cpamp-hq/cpamp@${slimDigest}`)
      ).toHaveLength(2);

      // 5c) T02 / F02: Symmetric single-role recovery (full on GHCR, slim absent everywhere) recovers slim from verified local OCI archive tarball (oci-archive:<file>)!
      const slimOciTar = join(workDir, 'slim.oci.tar');
      const fullOciTar = join(workDir, 'full.oci.tar');
      writeFileSync(slimOciTar, slimIndex);
      writeFileSync(fullOciTar, fullIndex);
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5-full': fullIndex,
      });
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'recover', SLIM_OCI_LAYOUT: slimOciTar },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('recovered_from_oci_archive');
      const symmetricCopies = readCopyCalls();
      expect(symmetricCopies).toHaveLength(5);
      expect(symmetricCopies.some((c) => c.at(-1) === 'docker://ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5-full')).toBe(false);
      expect(
        symmetricCopies.filter((c) => c.at(-2) === `oci-archive:${slimOciTar}`)
      ).toHaveLength(3);

      // 5d) T02 / F02: Mismatched local OCI layout digest fails closed BEFORE any remote copy!
      const badFullTar = join(workDir, 'bad-full.oci.tar');
      writeFileSync(badFullTar, '{"mismatched":true}');
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5': slimIndex,
      });
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
          cwd: new URL('..', import.meta.url),
          env: { ...baseEnv, REGISTRY_OPERATION: 'recover', FULL_OCI_LAYOUT: badFullTar },
          stdio: 'pipe',
        })
      ).toThrow();
      expect(readCopyCalls()).toHaveLength(0);

      // 5e) T01 / F01: Checkpoint resume when all 6 tags are absent (recovery failed right after checkpoint upload before pushing any tag) publishes all 6 exact tags from verified checkpoint archives with ALLOW_REBUILD_WHEN_ALL_ABSENT=false!
      resetState({});
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: {
          ...baseEnv,
          REGISTRY_OPERATION: 'recover',
          ALLOW_REBUILD_WHEN_ALL_ABSENT: 'false',
          SLIM_OCI_LAYOUT: slimOciTar,
          FULL_OCI_LAYOUT: fullOciTar,
        },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('recovered_from_oci_archive');
      expect(readCopyCalls()).toHaveLength(6);

      // 5f) T08 / F04 & T10: --reconcile-beta-aliases refuses non-Beta (RC/Stable) channels.beta targets with clear error, and leaves aliases unchanged when a different Beta tag is active.
      for (const nonBeta of ['v2.0.0-rc.1', 'v2.0.0']) {
        writeFileSync(logFile, '');
        let nonBetaErr = '';
        try {
          execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-beta-aliases'], {
            cwd: new URL('..', import.meta.url),
            env: { ...baseEnv, REGISTRY_OPERATION: '', FAKE_ACTIVE_BETA: nonBeta },
            stdio: 'pipe',
          });
        } catch (err) {
          nonBetaErr = String(err.stderr ?? err.message);
        }
        expect(nonBetaErr).toContain('refuses non-Beta (RC/Stable) stage targets');
        expect(readCopyCalls()).toHaveLength(0);
      }
      writeFileSync(logFile, '');
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-beta-aliases'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: '', FAKE_ACTIVE_BETA: 'v2.0.0-beta.6' },
        stdio: 'pipe',
      });
      expect(readCopyCalls()).toHaveLength(0);

      // 5g) GA-02 no floating RC alias: RC exact tags work for probe-absent/recover,
      //     while --reconcile-beta-aliases still refuses a live v2 RC release.
      const rcPairing = structuredClone(testPairing);
      rcPairing.version = '2.0.0-rc.1';
      writeFileSync(pairingPath, JSON.stringify(rcPairing));
      const rcEnv = {
        ...baseEnv,
        RELEASE_TAG: 'v2.0.0-rc.1',
        VERSION_TAG: '2.0.0-rc.1',
      };
      // probe-absent accepts canonical RC exact tags and confirms all six are absent.
      resetState({});
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...rcEnv, REGISTRY_OPERATION: 'probe-absent' },
        stdio: 'pipe',
      });
      // recover with all six RC tags absent respects the explicit all_absent permission.
      resetState({});
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: {
          ...rcEnv,
          REGISTRY_OPERATION: 'recover',
          ALLOW_REBUILD_WHEN_ALL_ABSENT: 'true',
        },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('all_absent');
      // recover resolves exact RC tags by digest and writes only exact RC destinations.
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0-rc.1': slimIndex,
        'ghcr.io/cpamp-hq/cpamp:2.0.0-rc.1-full': fullIndex,
      });
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...rcEnv, REGISTRY_OPERATION: 'recover' },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('recovered_by_digest');
      expect(readCopyCalls()).toHaveLength(4);
      expect(readCopyCalls().every((call) => !call.at(-1).includes(':beta'))).toBe(true);
      // --reconcile-beta-aliases STILL refuses to move beta/beta-full aliases to an RC.
      // GA-02 (Medium #1): the refusal is now an upfront fail-closed check on
      // VERSION_TAG that runs BEFORE api_get, so it refuses even when the live
      // active Beta channel still points at a different Beta tag.
      writeFileSync(logFile, '');
      const apiCallsBefore = readApiCalls().length;
      let rcAliasErr = '';
      try {
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-beta-aliases'], {
          cwd: new URL('..', import.meta.url),
          env: { ...rcEnv, REGISTRY_OPERATION: '', FAKE_ACTIVE_BETA: 'v2.0.0-beta.7' },
          stdio: 'pipe',
        });
      } catch (err) {
        rcAliasErr = String(err.stderr ?? err.message);
      }
      expect(rcAliasErr).toContain(
        'STOP: Beta-only OCI alias reconciliation refuses non-Beta version: 2.0.0-rc.1'
      );
      expect(readApiCalls().length).toBe(apiCallsBefore);
      expect(readCopyCalls()).toHaveLength(0);
      // Non-canonical RC tag is still rejected.
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
          cwd: new URL('..', import.meta.url),
          env: {
            ...baseEnv,
            REGISTRY_OPERATION: 'probe-absent',
            RELEASE_TAG: 'v2.0.0-rc.01',
            VERSION_TAG: '2.0.0-rc.01',
          },
          stdio: 'pipe',
        })
      ).toThrow();
      // 5h) GA-02 v2 Stable exact tags & --reconcile-stable-aliases:
      //     reconciles exact digests to latest/slim/2/2.x/full on cpamp repos ONLY,
      //     never touches cpa-manager-plus, rejects non-Stable upfront before API calls,
      //     and fails closed on missing exact tags, prerelease=true, or partial alias mismatch.
      const stablePairing = structuredClone(testPairing);
      stablePairing.version = '2.0.0';
      const stablePairingJson = JSON.stringify(stablePairing);
      const stablePairingPath = join(workDir, 'published-stable-pairing.json');
      const stablePairingSha = 'sha256:' + createHash('sha256').update(stablePairingJson).digest('hex');
      writeFileSync(stablePairingPath, stablePairingJson);
      writeFileSync(pairingPath, stablePairingJson);
      const stableEnv = {
        ...baseEnv,
        RELEASE_TAG: 'v2.0.0',
        VERSION_TAG: '2.0.0',
        FAKE_STABLE_PAIRING_PATH: stablePairingPath,
        FAKE_STABLE_PAIRING_DIGEST: stablePairingSha,
        FAKE_ACTIVE_STABLE: 'v2.0.0',
      };

      // --reconcile-beta-aliases still refuses v2.0.0 upfront before any API call.
      writeFileSync(logFile, '');
      const apiBeforeBetaRefusal = readApiCalls().length;
      let betaRefusalErr = '';
      try {
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-beta-aliases'], {
          cwd: new URL('..', import.meta.url),
          env: { ...stableEnv, REGISTRY_OPERATION: '', FAKE_ACTIVE_BETA: 'v2.0.0-beta.7' },
          stdio: 'pipe',
        });
      } catch (err) {
        betaRefusalErr = String(err.stderr ?? err.message);
      }
      expect(betaRefusalErr).toContain(
        'STOP: Beta-only OCI alias reconciliation refuses non-Beta version: 2.0.0'
      );
      expect(readApiCalls().length).toBe(apiBeforeBetaRefusal);
      expect(readCopyCalls()).toHaveLength(0);

      // --reconcile-stable-aliases refuses Beta and RC upfront before any API call.
      for (const nonStableEnv of [baseEnv, rcEnv]) {
        writeFileSync(logFile, '');
        const apiBeforeStableRefusal = readApiCalls().length;
        let stableRefusalErr = '';
        try {
          execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-stable-aliases'], {
            cwd: new URL('..', import.meta.url),
            env: { ...nonStableEnv, REGISTRY_OPERATION: '', FAKE_ACTIVE_STABLE: 'v2.0.0' },
            stdio: 'pipe',
          });
        } catch (err) {
          stableRefusalErr = String(err.stderr ?? err.message);
        }
        expect(stableRefusalErr).toContain(
          `STOP: Stable-only OCI alias reconciliation refuses non-Stable version: ${nonStableEnv.VERSION_TAG}`
        );
        expect(readApiCalls().length).toBe(apiBeforeStableRefusal);
        expect(readCopyCalls()).toHaveLength(0);
      }

      // probe-absent and recover work cleanly for canonical v2.0.0 exact tags.
      resetState({});
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...stableEnv, REGISTRY_OPERATION: 'probe-absent' },
        stdio: 'pipe',
      });
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0': slimIndex,
        'ghcr.io/cpamp-hq/cpamp:2.0.0-full': fullIndex,
      });
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...stableEnv, REGISTRY_OPERATION: 'recover' },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('recovered_by_digest');
      expect(readCopyCalls()).toHaveLength(4);

      // --reconcile-stable-aliases leaves aliases unchanged when a newer stable is active in update-index-v2.json.
      writeFileSync(logFile, '');
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-stable-aliases'], {
        cwd: new URL('..', import.meta.url),
        env: { ...stableEnv, REGISTRY_OPERATION: '', FAKE_ACTIVE_STABLE: 'v2.0.1' },
        stdio: 'pipe',
      });
      expect(readCopyCalls()).toHaveLength(0);

      // --reconcile-stable-aliases fails closed when update-index-v2.json has non-Stable channels.stable.
      writeFileSync(logFile, '');
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-stable-aliases'], {
          cwd: new URL('..', import.meta.url),
          env: { ...stableEnv, REGISTRY_OPERATION: '', FAKE_ACTIVE_STABLE: 'v2.0.0-rc.1' },
          stdio: 'pipe',
        })
      ).toThrow();
      expect(readCopyCalls()).toHaveLength(0);

      // --reconcile-stable-aliases fails closed if GitHub Release for v2.0.0 is still marked prerelease=true.
      writeFileSync(logFile, '');
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-stable-aliases'], {
          cwd: new URL('..', import.meta.url),
          env: { ...stableEnv, REGISTRY_OPERATION: '', FAKE_STABLE_PRERELEASE: 'true' },
          stdio: 'pipe',
        })
      ).toThrow();
      expect(readCopyCalls()).toHaveLength(0);

      // --reconcile-stable-aliases fails closed BEFORE any write if an exact tag is missing on seakee/cpamp.
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0': slimIndex,
        'ghcr.io/cpamp-hq/cpamp:2.0.0-full': fullIndex,
        'docker.io/seakee/cpamp:2.0.0': slimIndex,
      });
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-stable-aliases'], {
          cwd: new URL('..', import.meta.url),
          env: { ...stableEnv, REGISTRY_OPERATION: '' },
          stdio: 'pipe',
        })
      ).toThrow();
      expect(readCopyCalls()).toHaveLength(0);

      // --reconcile-stable-aliases succeeds when all exact tags match, writing exact 10 aliases on cpamp repos ONLY (never cpa-manager-plus).
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0': slimIndex,
        'ghcr.io/cpamp-hq/cpamp:2.0.0-full': fullIndex,
        'docker.io/seakee/cpamp:2.0.0': slimIndex,
        'docker.io/seakee/cpamp:2.0.0-full': fullIndex,
      });
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-stable-aliases'], {
        cwd: new URL('..', import.meta.url),
        env: { ...stableEnv, REGISTRY_OPERATION: '' },
        stdio: 'pipe',
      });
      const stableCopies = readCopyCalls();
      expect(stableCopies).toHaveLength(10);
      const writtenDestinations = stableCopies.map((call) => call.at(-1).replace('docker://', '')).sort();
      expect(writtenDestinations).toEqual([
        'docker.io/seakee/cpamp:2',
        'docker.io/seakee/cpamp:2.0',
        'docker.io/seakee/cpamp:full',
        'docker.io/seakee/cpamp:latest',
        'docker.io/seakee/cpamp:slim',
        'ghcr.io/cpamp-hq/cpamp:2',
        'ghcr.io/cpamp-hq/cpamp:2.0',
        'ghcr.io/cpamp-hq/cpamp:full',
        'ghcr.io/cpamp-hq/cpamp:latest',
        'ghcr.io/cpamp-hq/cpamp:slim',
      ]);
      expect(writtenDestinations.some((dest) => dest.includes('cpa-manager-plus'))).toBe(false);
      for (const call of stableCopies) {
        const src = call.at(-2);
        const dst = call.at(-1);
        expect(src).toBe(
          dst.endsWith(':full')
            ? `docker://ghcr.io/cpamp-hq/cpamp@${fullDigest}`
            : `docker://ghcr.io/cpamp-hq/cpamp@${slimDigest}`
        );
      }

      // Partial alias mismatch fails closed during post-write digest verification.
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0': slimIndex,
        'ghcr.io/cpamp-hq/cpamp:2.0.0-full': fullIndex,
        'docker.io/seakee/cpamp:2.0.0': slimIndex,
        'docker.io/seakee/cpamp:2.0.0-full': fullIndex,
      });
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh', '--reconcile-stable-aliases'], {
          cwd: new URL('..', import.meta.url),
          env: {
            ...stableEnv,
            REGISTRY_OPERATION: '',
            FAKE_CORRUPT_DST: 'docker.io/seakee/cpamp:full',
          },
          stdio: 'pipe',
        })
      ).toThrow();

      // Restore the Beta pairing for any later checks in this test.
      writeFileSync(pairingPath, pairingJson);
      // 6) T03: probe-absent rejects when ANY exact tag exists, and succeeds only when all 6 are absent.
      resetState({
        'ghcr.io/cpamp-hq/cpamp:2.0.0-beta.5': slimIndex,
      });
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
          cwd: new URL('..', import.meta.url),
          env: { ...baseEnv, REGISTRY_OPERATION: 'probe-absent' },
          stdio: 'pipe',
        })
      ).toThrow();
      resetState({});
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'probe-absent' },
        stdio: 'pipe',
      });

      // 7) T03: recover with all 6 absent fails closed by default, and reports all_absent only with explicit opt-in.
      expect(() =>
        execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
          cwd: new URL('..', import.meta.url),
          env: { ...baseEnv, REGISTRY_OPERATION: 'recover' },
          stdio: 'pipe',
        })
      ).toThrow();
      execFileSync('bash', ['bin/release/publish-v2-oci-tags.sh'], {
        cwd: new URL('..', import.meta.url),
        env: { ...baseEnv, REGISTRY_OPERATION: 'recover', ALLOW_REBUILD_WHEN_ALL_ABSENT: 'true' },
        stdio: 'pipe',
      });
      expect(readFileSync(statusFile, 'utf8').trim()).toBe('all_absent');
    } finally {
      rmSync(workDir, { recursive: true, force: true });
    }
  }, 30_000);
});
