import { createHash } from 'node:crypto';
import { readFileSync } from 'node:fs';

const CHECKED_SOURCE_BYTES = readFileSync(
  new URL('../../bin/release/embedded-third-party-inventory.txt', import.meta.url)
);
const CHECKED_SOURCE = JSON.parse(CHECKED_SOURCE_BYTES.toString('utf8'));
const REPO_LICENSE = readFileSync(new URL('../../LICENSE', import.meta.url));

const MODULES = {
  manager: 'apps/manager-server',
  ingress: 'apps/ingress',
  'runtime-supervisor': 'apps/runtime-supervisor',
};

export const SLOT_INVENTORY_COMPONENTS = Object.freeze([
  'manager',
  'web',
  'ingress',
  'runtime-supervisor',
]);

export const sha256Prefixed = (bytes) =>
  `sha256:${createHash('sha256').update(bytes).digest('hex')}`;

const safeDirKey = (name, version) => {
  const hash = createHash('sha256').update(`${name}@${version}`).digest('hex').slice(0, 12);
  return `dep-${hash}`;
};
/**
 * Builds a complete, image-evidence.py-compliant third-party license tree
 * backed by the checked-in bin/release/embedded-third-party-inventory.txt.
 */
export function buildCompliantSlotLicenseFixture(options = {}) {
  const status = options.status ?? 'VERIFIED_LICENSE_COLLECTION';
  const role = options.role ?? 'native';
  const sourceBytes = options.sourceBytes ?? CHECKED_SOURCE_BYTES;
  const source = options.source ?? CHECKED_SOURCE;

  const files = new Map();
  const components = {};
  const licenseCoverage = {};

  for (const component of SLOT_INVENTORY_COMPONENTS) {
    const dependencies = [];
    const inputs = {};

    if (Object.hasOwn(MODULES, component)) {
      const modDir = MODULES[component];
      for (const fileName of ['go.mod', 'go.sum']) {
        const key = `${modDir}/${fileName}`;
        if (source.inputs && Object.hasOwn(source.inputs, key)) {
          inputs[fileName] = source.inputs[key];
        }
      }
      const goMods = [
        ...(source.goModules?.[component] ?? []),
        { name: 'Go standard library and bundled sources', version: 'go1.26.12' },
      ];
      for (const mod of goMods) {
        const noticeRel = `${safeDirKey(mod.name, mod.version)}/LICENSE`;
        const noticeBody = Buffer.from(`License text for ${mod.name}@${mod.version}\n`, 'utf8');
        files.set(`share/licenses/${component}/${noticeRel}`, noticeBody);
        dependencies.push({
          name: mod.name,
          version: mod.version,
          notices: [{ path: noticeRel, sha256: sha256Prefixed(noticeBody) }],
        });
      }
    } else if (component === 'web') {
      for (const key of [
        'apps/web/package.json',
        'package-lock.json',
        'bin/release/third-party-license-sources/manifest.json',
      ]) {
        if (source.inputs && Object.hasOwn(source.inputs, key)) {
          inputs[key] = source.inputs[key];
        }
      }
      for (const [depName, depVersion] of Object.entries(source.webDependencies ?? {})) {
        const noticeRel = `${safeDirKey(depName, depVersion)}/LICENSE`;
        const noticeBody = Buffer.from(`License text for ${depName}@${depVersion}\n`, 'utf8');
        files.set(`share/licenses/web/${noticeRel}`, noticeBody);
        dependencies.push({
          name: depName,
          version: String(depVersion),
          notices: [{ path: noticeRel, sha256: sha256Prefixed(noticeBody) }],
        });
      }
      for (const bundled of source.webBundledSources ?? []) {
        const noticeRel = `${safeDirKey(bundled.name, bundled.version)}/LICENSE`;
        const noticeBody = Buffer.from(`Bundled notice for ${bundled.name}@${bundled.version}\n`, 'utf8');
        files.set(`share/licenses/web/${noticeRel}`, noticeBody);
        dependencies.push({
          name: bundled.name,
          version: bundled.version,
          notices: [{ path: noticeRel, sha256: sha256Prefixed(noticeBody) }],
        });
      }
    }

    const compInventory = {
      schemaVersion: 1,
      component,
      ecosystem: component === 'web' ? 'npm' : 'go',
      inputs,
      dependencies,
    };
    const compInventoryBytes = Buffer.from(JSON.stringify(compInventory, null, 2) + '\n', 'utf8');
    files.set(`share/licenses/${component}/inventory.json`, compInventoryBytes);
    components[component] = {
      inventorySHA256: sha256Prefixed(compInventoryBytes),
      inventory: compInventory,
    };
    licenseCoverage[component] = {
      policy: 'original-license-texts-fail-closed',
      originalTexts: 'complete-for-installed-dependencies',
      packages: dependencies.length,
    };
  }

  const thirdPartyInventory = {
    schemaVersion: 1,
    status,
    role,
    licenseCoverage,
    sourceInventorySHA256: sha256Prefixed(sourceBytes),
    components,
  };
  const thirdPartyInventoryBytes = Buffer.from(
    JSON.stringify(thirdPartyInventory, null, 2) + '\n',
    'utf8'
  );

  files.set('share/cpamp/release/third-party-inventory.txt', thirdPartyInventoryBytes);
  files.set('share/cpamp/release/source-dependency-inventory.json', sourceBytes);
  files.set('share/licenses/cpamp/LICENSE', REPO_LICENSE);

  return {
    files,
    sourceBytes,
    thirdPartyInventory,
    thirdPartyInventoryBytes,
    components,
    repoLicense: REPO_LICENSE,
  };
}

export function writeCompliantSlotLicenses(writeMember, options = {}) {
  const fixture = buildCompliantSlotLicenseFixture(options);
  for (const [relPath, bytes] of fixture.files.entries()) {
    writeMember(relPath, bytes, 0o444);
  }
  return fixture;
}
