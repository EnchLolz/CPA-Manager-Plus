import { execFileSync } from 'node:child_process';
import { mkdtempSync, readFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import type { Plugin } from 'vite';

export type LicenseNoticeKind = 'license' | 'trademark';
export type LicenseNoticeSourceKind = 'npm' | 'bundled-source';

export interface LicenseNoticeFileRef {
  path: string;
  textIndex: number;
  kind?: LicenseNoticeKind;
  /** Stable unique key: `<dependency name>@<version>/<path>` (trademark notices). */
  sourceKey?: string;
}

export interface LicenseNoticePackage {
  name: string;
  version: string;
  licenseExpression: string;
  sourceKind?: LicenseNoticeSourceKind;
  repository?: string;
  files: LicenseNoticeFileRef[];
}

export interface LicenseNoticesBundle {
  schemaVersion: 1;
  license: string;
  texts: string[];
  trademarkNotices: LicenseNoticeFileRef[];
  bundledSources: LicenseNoticePackage[];
  packages: LicenseNoticePackage[];
}

interface CollectedNotice {
  path: string;
  kind?: LicenseNoticeKind;
}

interface CollectedDependency {
  name: string;
  version: string;
  licenseExpression: string;
  sourceKind?: LicenseNoticeSourceKind;
  repository?: string;
  notices: CollectedNotice[];
}

const VIRTUAL_MODULE_ID = 'virtual:license-notices';
const RESOLVED_VIRTUAL_MODULE_ID = `\0${VIRTUAL_MODULE_ID}`;

const cache = new Map<string, LicenseNoticesBundle>();

const readInventory = (inventoryPath: string): CollectedDependency[] => {
  const parsed: unknown = JSON.parse(readFileSync(inventoryPath, 'utf8'));
  if (
    typeof parsed !== 'object' ||
    parsed === null ||
    Array.isArray(parsed) ||
    !('dependencies' in parsed) ||
    !Array.isArray(parsed.dependencies)
  ) {
    throw new Error('Web license collector inventory is missing its dependency list');
  }

  return parsed.dependencies.map((item: unknown) => {
    if (
      typeof item !== 'object' ||
      item === null ||
      Array.isArray(item) ||
      !('name' in item) ||
      typeof item.name !== 'string' ||
      !('version' in item) ||
      typeof item.version !== 'string' ||
      !('notices' in item) ||
      !Array.isArray(item.notices)
    ) {
      throw new Error('Web license collector inventory contains an invalid dependency');
    }
    const name = item.name;
    const version = item.version;
    const licenseExpression =
      'licenseExpression' in item &&
      typeof item.licenseExpression === 'string' &&
      item.licenseExpression.trim()
        ? item.licenseExpression
        : 'UNKNOWN';
    const sourceKind: LicenseNoticeSourceKind | undefined =
      'sourceKind' in item && item.sourceKind === 'bundled-source' ? 'bundled-source' : 'npm';
    const repository =
      'repository' in item && typeof item.repository === 'string' && item.repository.trim()
        ? item.repository
        : undefined;
    const notices = item.notices.map((notice: unknown): CollectedNotice => {
      if (
        typeof notice !== 'object' ||
        notice === null ||
        Array.isArray(notice) ||
        !('path' in notice) ||
        typeof notice.path !== 'string' ||
        !notice.path
      ) {
        throw new Error(`Web license collector notice path is invalid for ${name}@${version}`);
      }
      if ('kind' in notice && typeof notice.kind === 'string' && notice.kind) {
        if (notice.kind !== 'license' && notice.kind !== 'trademark') {
          throw new Error(
            `Web license collector notice kind is invalid for ${name}@${version}: ${notice.kind}`
          );
        }
        return { path: notice.path, kind: notice.kind };
      }
      return { path: notice.path };
    });
    return { name, version, licenseExpression, sourceKind, repository, notices };
  });
};

const readBundle = (repoRoot: string): LicenseNoticesBundle => {
  const cached = cache.get(repoRoot);
  if (cached) return cached;

  const license = readFileSync(path.join(repoRoot, 'LICENSE'), 'utf8');
  if (!license.trim() || !license.includes('MIT License')) {
    throw new Error('Repository root LICENSE is missing or does not contain MIT License text');
  }

  const collector = path.join(repoRoot, 'bin/release/collect-third-party-licenses.py');
  const outputDir = mkdtempSync(path.join(tmpdir(), 'cpamp-web-license-notices-'));
  try {
    const python = process.env.PYTHON || (process.platform === 'win32' ? 'python' : 'python3');
    try {
      execFileSync(python, [collector, 'web', '--root', repoRoot, '--output', outputDir], {
        encoding: 'utf8',
        stdio: ['ignore', 'pipe', 'pipe'],
      });
    } catch (error) {
      let stderr = '';
      if (error && typeof error === 'object' && 'stderr' in error) {
        const raw = error.stderr;
        if (typeof raw === 'string') stderr = raw.trim();
        else if (Buffer.isBuffer(raw)) stderr = raw.toString('utf8').trim();
      }
      throw new Error(
        `Failed to collect Web third-party licenses for the offline notice bundle${stderr ? `: ${stderr}` : ''}`,
        { cause: error }
      );
    }

    // Deduplicate byte-identical notice texts (many npm packages share the exact
    // same verbatim license text) to keep the single-HTML bundle lean without
    // altering or omitting any original notice content.
    const texts: string[] = [];
    const textIndexByContent = new Map<string, number>();

    const packages: LicenseNoticePackage[] = [];
    const bundledSources: LicenseNoticePackage[] = [];
    const trademarkNotices: LicenseNoticeFileRef[] = [];

    const readNotice = (noticePath: string): { path: string; textIndex: number } => {
      const segments = noticePath.split('/');
      const text = readFileSync(path.join(outputDir, noticePath), 'utf8');
      let textIndex = textIndexByContent.get(text);
      if (textIndex === undefined) {
        textIndex = texts.length;
        texts.push(text);
        textIndexByContent.set(text, textIndex);
      }
      return {
        path: segments.length > 1 ? segments.slice(1).join('/') : noticePath,
        textIndex,
      };
    };

    for (const dependency of readInventory(path.join(outputDir, 'inventory.json'))) {
      const files: LicenseNoticeFileRef[] = [];
      for (const notice of dependency.notices) {
        const fileRef = readNotice(notice.path);
        if (notice.kind === 'trademark') {
          // Keep the owning dependency identity alongside the repo-relative
          // path: two bundled sources can each ship `TRADEMARKS.txt`, and the
          // dialog needs a unique React key per notice.
          trademarkNotices.push({
            ...fileRef,
            kind: 'trademark',
            sourceKey: `${dependency.name}@${dependency.version}/${fileRef.path}`,
          });
        } else {
          files.push(notice.kind ? { ...fileRef, kind: notice.kind } : fileRef);
        }
      }
      const record: LicenseNoticePackage = {
        name: dependency.name,
        version: dependency.version,
        licenseExpression: dependency.licenseExpression,
        ...(dependency.sourceKind === 'bundled-source'
          ? { sourceKind: 'bundled-source' as const }
          : {}),
        ...(dependency.repository ? { repository: dependency.repository } : {}),
        files,
      };
      if (dependency.sourceKind === 'bundled-source') {
        bundledSources.push(record);
      } else {
        packages.push(record);
      }
    }

    if (bundledSources.length === 0) {
      throw new Error('Web license notices are missing pinned bundled/upstream license sources');
    }
    if (trademarkNotices.length === 0) {
      throw new Error('Web license notices are missing the third-party provider trademark notice');
    }

    const bundle: LicenseNoticesBundle = {
      schemaVersion: 1,
      license,
      texts,
      trademarkNotices,
      bundledSources,
      packages,
    };
    cache.set(repoRoot, bundle);
    return bundle;
  } finally {
    rmSync(outputDir, { recursive: true, force: true });
  }
};

export function serializeLicenseNoticesModule(bundle: LicenseNoticesBundle): string {
  // Panel Lite inlines this module into a single `<script>`. Encoding via
  // `JSON.parse(<safeJson>)` keeps `<`, `>`, and Unicode line separators
  // escaped (`\u003c`, `\u003e`, `\u2028`, `\u2029`) across JS/Rolldown
  // minification and `vite-plugin-singlefile` inlining, preventing any case
  // variant of `</script`, `<script`, `<!--`, or `-->` from appearing in the
  // emitted script body while preserving exact original text fidelity.
  const safeJson = JSON.stringify(bundle)
    .replace(/</g, '\\u003c')
    .replace(/>/g, '\\u003e')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
  return `export default JSON.parse(${JSON.stringify(safeJson)});\n`;
}

export function licenseNoticesPlugin(repoRoot: string): Plugin {
  return {
    name: 'cpamp-license-notices',
    resolveId(id) {
      return id === VIRTUAL_MODULE_ID ? RESOLVED_VIRTUAL_MODULE_ID : null;
    },
    load(id) {
      if (id !== RESOLVED_VIRTUAL_MODULE_ID) return null;
      return serializeLicenseNoticesModule(readBundle(repoRoot));
    },
  };
}
