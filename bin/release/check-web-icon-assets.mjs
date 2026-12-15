import { existsSync, readFileSync } from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const bundlePath = path.resolve(repoRoot, process.argv[2] || 'apps/web/dist/index.html');

const assets = [
  {
    id: 'cpamp-favicon',
    href: 'favicon.ico',
    source: 'apps/web/public/favicon.ico',
    dataUrlPrefix: 'data:image/x-icon;base64,',
  },
  {
    id: 'cpamp-apple-touch-icon',
    href: 'apple-touch-icon.png',
    source: 'apps/web/public/apple-touch-icon.png',
    dataUrlPrefix: 'data:image/png;base64,',
  },
];

const escapeRegExp = (value) => value.replace(/[.*+?^$()|[\]\\]/g, '\\$&');

if (!existsSync(bundlePath)) {
  console.error(`Missing web bundle: ${path.relative(repoRoot, bundlePath)}`);
  process.exit(1);
}

const bundle = readFileSync(bundlePath, 'utf8');
const failures = [];

for (const asset of assets) {
  const sourcePath = path.resolve(repoRoot, asset.source);
  const base64 = readFileSync(sourcePath).toString('base64');
  const tagPattern = new RegExp(
    `<link\\b[^>]*\\bid=["']${escapeRegExp(asset.id)}["'][^>]*>`,
    'i'
  );
  const tag = bundle.match(tagPattern)?.[0] || '';
  const hrefPattern = new RegExp(
    `\\bhref=["']/?${escapeRegExp(asset.href)}["']`,
    'i'
  );

  const expectedFallback = `${asset.dataUrlPrefix}${base64}`;
  const fallbackPattern = new RegExp(
    `\\bdata-cpamp-fallback=["']${escapeRegExp(expectedFallback)}["']`,
    'i'
  );

  if (!tag || !hrefPattern.test(tag)) {
    failures.push(`${asset.id} does not retain the root-resource href in the built HTML`);
  }
  if (!tag || !fallbackPattern.test(tag)) {
    failures.push(`${asset.source} is not bound to the correct link fallback in the built HTML`);
  }
}
const svgSourcePath = path.resolve(repoRoot, 'apps/web/src/assets/brand/favicon.svg');
const svgBase64 = readFileSync(svgSourcePath).toString('base64');
const svgLinks = (bundle.match(/<link\b[^>]*>/gi) || []).filter(
  (tag) => /\brel=["']icon["']/i.test(tag) && /\btype=["']image\/svg\+xml["']/i.test(tag)
);
if (
  svgLinks.length !== 1 ||
  svgLinks[0].match(/\bhref=["']([^"']+)["']/i)?.[1] !== `data:image/svg+xml;base64,${svgBase64}`
) {
  failures.push('apps/web/src/assets/brand/favicon.svg is not embedded verbatim in the built HTML');
}

if (failures.length > 0) {
  console.error([
    `Web icon artifact validation failed: ${path.relative(repoRoot, bundlePath)}`,
    ...failures.map((failure) => `- ${failure}`),
  ].join('\n'));
  process.exit(1);
}

if (!bundle.includes('X-CPAMP-Asset') || !bundle.includes('apple-touch-icon') || !bundle.includes('favicon')) {
  console.error('Web icon CPAMP marker probe is missing from the built HTML');
  process.exit(1);
}

console.log(
  `Web icon root resources, marker probe, and bound embedded fallbacks are present: ${path.relative(repoRoot, bundlePath)}`
);
