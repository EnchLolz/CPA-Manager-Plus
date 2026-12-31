import { mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import vm from 'node:vm';
import { describe, expect, it } from 'vitest';
import { build } from 'vite';
import { viteSingleFile } from 'vite-plugin-singlefile';
import { serializeLicenseNoticesModule } from '../apps/web/build/licenseNoticesPlugin.ts';
import { assertPanelInlineScriptsSafe } from '../bin/build/check-fullweb-build.mjs';

const SYNTHETIC_EDGE_SEQUENCES = [
  'lowercase </script> close tag',
  'uppercase </SCRIPT> close tag',
  'mixed-case </ScRiPt> close tag',
  'open comment <!-- and close comment --> markers',
  'nested <script>void(1)</script> and <SCRIPT data-test="x"></SCRIPT>',
  'quotes "double", \'single\', `backticks`, and ${templateExpr}',
  'backslashes \\\\ and \\u003c literal text',
  'unicode line separators \u2028 and \u2029 inside notice body',
].join('\n');

function buildSyntheticBundle() {
  return {
    schemaVersion: 1,
    license: `MIT License\n\n${SYNTHETIC_EDGE_SEQUENCES}`,
    texts: [
      `First package notice:\n${SYNTHETIC_EDGE_SEQUENCES}`,
      `Second trademark notice:\n<!-- comment --> --> </ScRiPt>\u2028\u2029`,
    ],
    trademarkNotices: [
      {
        path: 'TRADEMARKS.txt',
        textIndex: 1,
        kind: 'trademark',
        sourceKey: 'example/bundled@12345678/TRADEMARKS.txt',
      },
    ],
    bundledSources: [
      {
        name: 'example/source-one',
        version: '12345678',
        licenseExpression: 'MIT',
        sourceKind: 'bundled-source',
        files: [{ path: 'LICENSE', textIndex: 0, kind: 'license' }],
      },
      {
        name: 'example/source-two',
        version: '23456789',
        licenseExpression: 'ISC',
        sourceKind: 'bundled-source',
        files: [{ path: 'LICENSE', textIndex: 0, kind: 'license' }],
      },
      {
        name: 'example/source-three',
        version: '34567890',
        licenseExpression: 'Apache-2.0',
        sourceKind: 'bundled-source',
        files: [{ path: 'LICENSE', textIndex: 0, kind: 'license' }],
      },
    ],
    packages: [
      {
        name: 'synthetic-pkg',
        version: '1.0.0',
        licenseExpression: 'MIT',
        sourceKind: 'npm',
        files: [{ path: 'LICENSE', textIndex: 0, kind: 'license' }],
      },
    ],
  };
}

describe('Panel Lite inline script license serialization', () => {
  it('escapes HTML script/comment sequences and Unicode separators with exact JS round-trip fidelity', () => {
    const bundle = buildSyntheticBundle();
    const moduleCode = serializeLicenseNoticesModule(bundle);

    expect(moduleCode).not.toMatch(/<\/?script/i);
    expect(moduleCode).not.toContain('<');
    expect(moduleCode).not.toContain('>');
    expect(moduleCode).not.toContain('<!--');
    expect(moduleCode).not.toContain('-->');
    expect(moduleCode).not.toMatch(/[\u2028\u2029]/);

    // Evaluate the serialized ES module expression directly in a fresh VM context.
    const expr = moduleCode.replace(/^export default /, '').replace(/;\s*$/, '');
    const roundTripped = vm.runInNewContext(`(${expr})`);
    expect(roundTripped).toEqual(bundle);
    expect(roundTripped.license).toBe(bundle.license);
    expect(roundTripped.texts).toEqual(bundle.texts);
  });

  it('keeps synthetic edge-case notice text inert inside a real Vite + vite-plugin-singlefile build', async () => {
    const bundle = buildSyntheticBundle();
    const dir = mkdtempSync(path.join(tmpdir(), 'cpamp-panel-script-safety-'));
    try {
      writeFileSync(
        path.join(dir, 'index.html'),
        [
          '<!doctype html>',
          '<html>',
          '<head>',
          '<script>document.documentElement.dataset.theme="light";</script>',
          '<script type="module" src="/src/main.js"></script>',
          '</head>',
          '<body><div id="root"></div></body>',
          '</html>',
        ].join('\n')
      );
      const srcDir = path.join(dir, 'src');
      mkdirSync(srcDir, { recursive: true });
      writeFileSync(
        path.join(srcDir, 'main.js'),
        'import notices from "virtual:license-notices";\nglobalThis.__renderedNotices = notices;\n'
      );

      await build({
        root: dir,
        logLevel: 'silent',
        plugins: [
          {
            name: 'synthetic-license-notices',
            resolveId(id) {
              return id === 'virtual:license-notices' ? '\0virtual:license-notices' : null;
            },
            load(id) {
              if (id !== '\0virtual:license-notices') return null;
              return serializeLicenseNoticesModule(bundle);
            },
          },
          viteSingleFile({ removeViteModuleLoader: true }),
        ],
        build: {
          outDir: path.join(dir, 'dist'),
          assetsInlineLimit: 100_000_000,
          cssCodeSplit: false,
          rollupOptions: {
            output: { codeSplitting: false },
          },
        },
      });

      const html = readFileSync(path.join(dir, 'dist/index.html'), 'utf8');
      const result = assertPanelInlineScriptsSafe(html, {
        expectedScriptCount: 2,
        requireLicenseBundle: true,
      });
      expect(result.scriptCount).toBe(2);
      expect(result.licenseBundle).toEqual(bundle);

      // Simulate browser HTML parsing by extracting the module <script> body via HTML5 tag boundaries.
      const moduleOpen = html.indexOf('<script type="module"');
      const moduleOpenEnd = html.indexOf('>', moduleOpen);
      const moduleClose = html.indexOf('</script>', moduleOpenEnd);
      expect(moduleOpen).toBeGreaterThan(-1);
      expect(moduleClose).toBe(html.lastIndexOf('</script>'));
      const moduleBody = html.slice(moduleOpenEnd + 1, moduleClose);

      const sandbox = { globalThis: {} };
      sandbox.globalThis = sandbox;
      vm.runInNewContext(moduleBody, sandbox);
      expect(sandbox.__renderedNotices).toEqual(bundle);
    } finally {
      rmSync(dir, { recursive: true, force: true });
    }
  });

  it('rejects unescaped </script variants, HTML comment openers, Unicode separators, and truncated scripts', () => {
    const validTheme = '<script>document.documentElement.dataset.theme="light";</script>';
    const validMod = '<script type="module">console.log("ok");</script>';

    expect(() =>
      assertPanelInlineScriptsSafe(
        `<!doctype html><html><head>${validTheme}<script type="module">const x="</SCRIPT><div>";</script></head></html>`,
        { expectedScriptCount: 2, requireLicenseBundle: false }
      )
    ).toThrow(/failed full JS\/ESM parse|unescaped/i);

    expect(() =>
      assertPanelInlineScriptsSafe(
        `<!doctype html><html><head>${validTheme}<script type="module">const x="</ScRiPt><script>void(0)</script>";</script></head></html>`,
        { expectedScriptCount: 2, requireLicenseBundle: false }
      )
    ).toThrow(/failed full JS\/ESM parse|exact|inline <script> blocks/i);

    expect(() =>
      assertPanelInlineScriptsSafe(
        `<!doctype html><html><head>${validTheme}<script type="module">const x="<!--";</script></head></html>`,
        { expectedScriptCount: 2, requireLicenseBundle: false }
      )
    ).toThrow(/HTML comment opener/);

    expect(() =>
      assertPanelInlineScriptsSafe(
        `<!doctype html><html><head>${validTheme}<script type="module">const x="\u2028";</script></head></html>`,
        { expectedScriptCount: 2, requireLicenseBundle: false }
      )
    ).toThrow(/Unicode line separator/);

    expect(() =>
      assertPanelInlineScriptsSafe(
        `<!doctype html><html><head>${validTheme}${validMod}<script>void(0)</script></head></html>`,
        { expectedScriptCount: 2, requireLicenseBundle: false }
      )
    ).toThrow(/exactly 2 inline <script> blocks/);

    // Bundle JSON containing raw < or --> even inside valid JS syntax must be rejected.
    const rawAngleBundle = {
      ...buildSyntheticBundle(),
      license: 'MIT License --> <span/>',
      texts: ['plain notice', 'plain trademark'],
    };
    expect(() =>
      assertPanelInlineScriptsSafe(
        `<!doctype html><html><head>${validTheme}<script type="module">const b=JSON.parse(${JSON.stringify(JSON.stringify(rawAngleBundle))});console.log(b);</script></head></html>`,
        { expectedScriptCount: 2, requireLicenseBundle: true }
      )
    ).toThrow(/unescaped < or >/);
  });
});
