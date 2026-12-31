import assert from 'node:assert/strict';
import { readFileSync, readdirSync, existsSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import path from 'node:path';
import vm from 'node:vm';
import { parseAst } from 'vite';

function findSerializedLicenseBundleCall(ast, body) {
  const stack = [ast];
  while (stack.length > 0) {
    const node = stack.pop();
    if (!node || typeof node !== 'object') continue;
    if (
      node.type === 'CallExpression' &&
      node.callee?.type === 'MemberExpression' &&
      !node.callee.computed &&
      node.callee.object?.type === 'Identifier' &&
      node.callee.object.name === 'JSON' &&
      node.callee.property?.type === 'Identifier' &&
      node.callee.property.name === 'parse' &&
      node.arguments?.length === 1
    ) {
      const arg = node.arguments[0];
      let jsonText = null;
      if (arg.type === 'Literal' && typeof arg.value === 'string') {
        jsonText = arg.value;
      } else if (
        arg.type === 'TemplateLiteral' &&
        arg.expressions.length === 0 &&
        arg.quasis.length === 1
      ) {
        jsonText = arg.quasis[0].value.cooked;
      }
      if (typeof jsonText === 'string' && jsonText.includes('"schemaVersion"')) {
        let parsed;
        try {
          parsed = JSON.parse(jsonText);
        } catch {
          parsed = null;
        }
        if (
          parsed &&
          typeof parsed === 'object' &&
          parsed.schemaVersion === 1 &&
          typeof parsed.license === 'string' &&
          Array.isArray(parsed.bundledSources) &&
          Array.isArray(parsed.trademarkNotices) &&
          Array.isArray(parsed.packages)
        ) {
          return {
            rawSource: body.slice(arg.start, arg.end),
            parsed,
          };
        }
      }
    }
    for (const value of Object.values(node)) {
      if (Array.isArray(value)) {
        for (const item of value) stack.push(item);
      } else if (value && typeof value === 'object' && 'type' in value) {
        stack.push(value);
      }
    }
  }
  return null;
}

export function assertPanelInlineScriptsSafe(
  panelHtml,
  { expectedScriptCount = 2, requireLicenseBundle = true } = {}
) {
  assert.equal(typeof panelHtml, 'string', 'Panel HTML must be a string');
  const openPattern = /<script(?=[\s/>])/gi;
  const closePattern = /<\/script(?=[\s/>])[^>]*>/gi;
  const scripts = [];
  let cursor = 0;

  while (cursor < panelHtml.length) {
    openPattern.lastIndex = cursor;
    const openMatch = openPattern.exec(panelHtml);
    if (!openMatch) {
      const trailingHtml = panelHtml.slice(cursor);
      assert(!/<\/script/i.test(trailingHtml), 'Panel HTML contains an unmatched </script> tag');
      break;
    }
    const precedingHtml = panelHtml.slice(cursor, openMatch.index);
    assert(!/<\/script/i.test(precedingHtml), 'Panel HTML contains an unmatched </script> tag');
    const tagEnd = panelHtml.indexOf('>', openMatch.index);
    assert(tagEnd !== -1, 'Panel inline script opening tag is unterminated');
    const openTag = panelHtml.slice(openMatch.index, tagEnd + 1);

    closePattern.lastIndex = tagEnd + 1;
    const closeMatch = closePattern.exec(panelHtml);
    assert(closeMatch !== null, 'Panel inline script closing tag missing');
    const closeEnd = closeMatch.index + closeMatch[0].length - 1;
    const body = panelHtml.slice(tagEnd + 1, closeMatch.index);

    assert(
      !/<\/script/i.test(body),
      'Panel inline script body contains an unescaped case-insensitive </script terminator'
    );
    assert(
      !body.includes('<!--'),
      'Panel inline script body contains an unescaped HTML comment opener'
    );
    assert(
      !/[\u2028\u2029]/.test(body),
      'Panel inline script body contains an unescaped Unicode line separator'
    );

    let ast;
    try {
      ast = parseAst(body);
    } catch (err) {
      throw new assert.AssertionError({
        message: `Panel inline script #${scripts.length + 1} failed full JS/ESM parse: ${err.message}`,
      });
    }
    if (!/\btype=["']?module\b/i.test(openTag)) {
      try {
        new vm.Script(body);
      } catch (err) {
        throw new assert.AssertionError({
          message: `Panel classic inline script #${scripts.length + 1} failed JS parse: ${err.message}`,
        });
      }
    }

    let next = closeEnd + 1;
    while (next < panelHtml.length && /\s/.test(panelHtml[next])) next += 1;
    assert(
      next >= panelHtml.length || panelHtml[next] === '<',
      'Panel inline script contains unescaped HTML-closing content followed by non-markup'
    );
    scripts.push({ openTag, body, ast });
    cursor = closeEnd + 1;
  }

  assert.equal(
    scripts.length,
    expectedScriptCount,
    `Panel HTML must contain exactly ${expectedScriptCount} inline <script> blocks (found ${scripts.length})`
  );

  let licenseBundle = null;
  for (const script of scripts) {
    const found = findSerializedLicenseBundleCall(script.ast, script.body);
    if (found) {
      licenseBundle = found;
      break;
    }
  }
  if (requireLicenseBundle) {
    assert(licenseBundle !== null, 'Panel inline script bundle is missing serialized license notices');
    const { rawSource, parsed } = licenseBundle;
    assert(
      !rawSource.includes('<') && !rawSource.includes('>'),
      'Serialized license bundle contains unescaped < or > in script body'
    );
    assert(
      !/<\/?script/i.test(rawSource) && !rawSource.includes('<!--') && !rawSource.includes('-->'),
      'Serialized license bundle contains HTML script or comment sequence'
    );
    assert(
      !/[\u2028\u2029]/.test(rawSource),
      'Serialized license bundle contains unescaped Unicode line separator'
    );
    assert(parsed.license.includes('MIT License'), 'Serialized license bundle missing CPAMP MIT license');
    assert(parsed.bundledSources.length >= 3, 'Serialized license bundle missing bundled sources');
    assert(parsed.trademarkNotices.length >= 1, 'Serialized license bundle missing trademark notices');
    assert(parsed.packages.length > 0, 'Serialized license bundle missing package notices');
  }

  return { scriptCount: scripts.length, licenseBundle: licenseBundle?.parsed ?? null };
}

export function runCli() {
  const root = fileURLToPath(new URL('../../', import.meta.url));
  const dist = path.join(root, 'apps/web/dist/fullweb');
  const read = (name) => readFileSync(path.join(dist, name), 'utf8');
  const manifest = JSON.parse(read('.vite/manifest.json'));
  const graph = JSON.parse(read('.vite/chunk-graph.json'));
const entry = Object.values(manifest).find((item) => item.isEntry);
assert(entry, 'Full Web entry missing');
assert(
  Object.values(manifest).some((item) => item.isDynamicEntry),
  'lazy route missing'
);
const initial = new Set();
function walk(file) {
  if (initial.has(file)) return;
  initial.add(file);
  for (const dependency of graph[file].imports) walk(dependency);
}
walk(entry.file);
const initialModules = [...initial].flatMap((file) => graph[file].modules);
assert(
  !initialModules.some((id) => /ConsoleCarrier|\/features\/|codemirror|\/yaml\/|echarts/i.test(id)),
  'Bootstrap eagerly imports Console/heavy code'
);
const wrappedModule = (id) => /\/(?:features\/wrapped|shared\/sharing)\//.test(id);
const wrappedChunks = Object.entries(graph).filter(([, chunk]) => chunk.modules.some(wrappedModule));
assert(wrappedChunks.length > 0, 'Full Web Wrapped chunk missing');
assert(wrappedChunks.every(([file]) => !initial.has(file)), 'Full Web eagerly imports Wrapped');
assert(
  Object.values(manifest).some((item) =>
    item.isDynamicEntry && graph[item.file]?.modules.some((id) => id.endsWith('/WrappedPage.tsx'))
  ),
  'Full Web Wrapped page is not a dynamic entry'
);
assert(
  Object.values(graph).some((chunk) =>
    chunk.modules.some((id) => id.includes('ConsoleCarrier.tsx'))
  ),
  'Console seam not in same build'
);

// BootstrapHandler.loadingGraph() admits the lazy offline license dialog by
// its exact manifest key. Drift in the dialog path or the Vite root silently
// drops that entry to 404 on the pre-auth Bootstrap UI, so the real build must
// keep the key, both emitted assets, and a static closure free of Console and
// heavy feature code.
const licenseDialogKey = '../src/components/common/LicenseNoticesDialog.tsx';
const licenseDialog = manifest[licenseDialogKey];
assert(licenseDialog, `LicenseNoticesDialog manifest entry missing: ${licenseDialogKey}`);
assert(
  /^assets\/[^/]+\.js$/.test(licenseDialog.file || ''),
  `LicenseNoticesDialog JS chunk missing: ${licenseDialog.file}`
);
assert(
  Array.isArray(licenseDialog.css) &&
    licenseDialog.css.length > 0 &&
    licenseDialog.css.every((file) => /^assets\/[^/]+\.css$/.test(file)),
  `LicenseNoticesDialog CSS chunk missing: ${JSON.stringify(licenseDialog.css)}`
);
for (const file of [licenseDialog.file, ...(licenseDialog.css || [])]) {
  assert(
    existsSync(path.join(dist, file)),
    `missing LicenseNoticesDialog asset ${file}`
  );
}
const licenseDialogClosure = new Set();
function walkLicenseDialog(file) {
  if (licenseDialogClosure.has(file)) return;
  licenseDialogClosure.add(file);
  for (const dependency of graph[file].imports) walkLicenseDialog(dependency);
}
walkLicenseDialog(licenseDialog.file);
const licenseDialogModules = [...licenseDialogClosure].flatMap(
  (file) => graph[file].modules
);
assert(
  licenseDialogModules.some((id) => id.includes('LicenseNoticesDialog.tsx')),
  'LicenseNoticesDialog module missing from its own chunk'
);
assert(
  !licenseDialogModules.some((id) =>
    /ConsoleCarrier|\/features\/|codemirror|\/yaml\/|echarts/i.test(id)
  ),
  'LicenseNoticesDialog statically imports Console/heavy code'
);
const emitted = readdirSync(path.join(dist, 'assets'));
assert(emitted.filter((name) => name.endsWith('.js')).length >= 2, 'JS not split');
assert(emitted.filter((name) => name.endsWith('.css')).length >= 2, 'CSS not split');
assert(
  emitted.some((name) => name.endsWith('.svg')),
  'static asset not split'
);
assert(read('index.html').includes('./assets/'), 'HTML must reference external assets');
assert(!read('index.html').includes('data:image'), 'Full Web assets were inlined');
const fullWebHtml = read('index.html');
const fullWebLinks = fullWebHtml.match(/<link\b[^>]*>/gi) || [];
const fullWebSvgFaviconLink = fullWebLinks.find(
  (tag) => /\brel=["']icon["']/i.test(tag) && /\btype=["']image\/svg\+xml["']/i.test(tag)
);
const fullWebSvgFaviconHref = fullWebSvgFaviconLink?.match(
  /\bhref="(\.\/assets\/favicon-[A-Za-z0-9_-]{8,}\.svg)"/
)?.[1];
assert(
  fullWebSvgFaviconHref,
  'Full Web must link a double-quoted hashed ./assets/favicon-<hash>.svg'
);
const fullWebSvgFaviconPath = path.join(dist, fullWebSvgFaviconHref.replace(/^\.\//, ''));
assert(
  existsSync(fullWebSvgFaviconPath),
  `missing Full Web SVG favicon asset ${fullWebSvgFaviconHref}`
);
const canonicalFaviconSvg = readFileSync(
  path.join(root, 'apps/web/src/assets/brand/favicon.svg')
);
assert.equal(
  Buffer.compare(readFileSync(fullWebSvgFaviconPath), canonicalFaviconSvg),
  0,
  'Full Web SVG favicon must match canonical apps/web/src/assets/brand/favicon.svg'
);
const fullWebIcoFaviconLink = fullWebLinks.find(
  (tag) =>
    /\brel=["']icon["']/i.test(tag) &&
    /\bhref=["']\/favicon\.ico(?:\?[^"']*)?["']/i.test(tag)
);
assert(fullWebIcoFaviconLink, 'Full Web must keep /favicon.ico fallback link');
for (const item of Object.values(manifest)) {
  for (const file of [item.file, ...(item.css || []), ...(item.assets || [])])
    assert(existsSync(path.join(dist, file)), `missing dist resource ${file}`);
}
const panelDir = path.join(root, 'apps/web/dist/panel');
const panel = readFileSync(path.join(panelDir, 'management.html'), 'utf8');
assert.deepEqual(
  readdirSync(panelDir),
  ['management.html'],
  'Panel Lite must be one HTML artifact'
);
assert(
  !/(?:src|href)=["'](?:\.\/)?assets\//.test(panel),
  'Panel references runtime sibling resources'
);
assert(panel.includes('<script') && panel.includes('<style'), 'Panel JS/CSS missing');
assert(
  !/\/annual-review|\/annual-story|analytics\/wrapped\/|--wrapped-bg-canvas|--story-bg|honor_chronometer_keeper_title|webglcontextlost/.test(panel),
  'Panel retained Wrapped routes, styles, translations, or rendering code'
);

// The offline license notices are serialized into the single-file Panel JS
// bundle. Every notice string must remain inert inside the inline `<script>`
// element: an unescaped case-insensitive `</script` terminator in the payload
// would end the script early and leak the rest of the bundle into the HTML
// document, and an unescaped `<!--` would switch the tokenizer into script
// data escaped state. The license plugin escapes `</script` (any case) and
// `<!--`, and vite-plugin-singlefile re-escapes the inlined code, so each
// script body must contain neither and must close with only markup or
// whitespace after its closing tag.
assertPanelInlineScriptsSafe(panel, { expectedScriptCount: 2, requireLicenseBundle: true });

// Panel Lite must remain portable to a CPA host that does not own CPAMP's
// fixed root brand routes. Bind the embedded iOS icon to the canonical PNG.
const appleTouchIcon = readFileSync(
  path.join(root, 'apps/manager-server/internal/httpapi/web/apple-touch-icon.png')
);
const touchLinks = (panel.match(/<link\b[^>]*>/gi) || []).filter((tag) =>
  /\brel=["']apple-touch-icon["']/i.test(tag)
);
assert.equal(touchLinks.length, 1, 'Panel must declare exactly one Apple touch icon');
assert(
  /\bsizes=["']180x180["']/i.test(touchLinks[0]),
  'Panel Apple touch icon size is missing'
);
const touchHref = touchLinks[0].match(/\bhref=["']([^"']+)["']/i)?.[1];
assert.equal(
  touchHref,
  'data:image/png;base64,' + appleTouchIcon.toString('base64'),
  'Panel Apple touch icon must embed the canonical PNG'
);
const faviconIco = readFileSync(
  path.join(root, 'apps/manager-server/internal/httpapi/web/favicon.ico')
);
const iconLinks = (panel.match(/<link\b[^>]*>/gi) || []).filter((tag) =>
  /\brel=["']icon["']/i.test(tag)
);
const svgIconLink = iconLinks.find((tag) => /\btype=["']image\/svg\+xml["']/i.test(tag));
const icoIconLink = iconLinks.find((tag) => /\btype=["']image\/x-icon["']/i.test(tag));
assert(svgIconLink, 'Panel must declare an SVG favicon');
assert.equal(
  svgIconLink.match(/\bhref=["']([^"']+)["']/i)?.[1],
  'data:image/svg+xml;base64,' + canonicalFaviconSvg.toString('base64'),
  'Panel SVG favicon must embed the canonical favicon.svg'
);
assert(icoIconLink, 'Panel must declare an ICO fallback favicon');
assert.equal(
  icoIconLink.match(/\bhref=["']([^"']+)["']/i)?.[1],
  'data:image/x-icon;base64,' + faviconIco.toString('base64'),
  'Panel ICO favicon must embed the canonical favicon.ico'
);
assert(
  !panel.includes('/usage-service/updates') && !panel.includes('/usage-service/runtime/updates'),
  'Panel retained Manager update transport'
);
  console.log(
    JSON.stringify(
      {
        fullWebEntry: entry.file,
        lazyRoutes: Object.values(manifest)
          .filter((item) => item.isDynamicEntry)
          .map((item) => item.file),
        assets: emitted,
        initialModuleCount: initialModules.length,
        panel: 'single-file management.html',
      },
      null,
      2
    )
  );
}

if (process.argv[1] && path.resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  runCli();
}
