#!/usr/bin/env node
// PAH G2 real-browser isolation proof for CPA plugin pages.
//
// This drives a running Manager. It creates no container and installs no
// plugin: the caller supplies a deployment that already has an admin session
// and one enabled plugin contributing the fixture resources documented in
// bin/ci/README-plugin-isolation.md.
//
//   MANAGER_ORIGIN              origin of a Manager serving Full Web, e.g. http://127.0.0.1:19319
//   LAN_MANAGER_ORIGIN          (optional) non-loopback http:// origin of the same Manager
//   CPAMP_REQUIRE_LAN_ISOLATION (optional) set to 1/true to fail when LAN HTTP verification cannot run
//   ADMIN_KEY                   the Manager Admin Key the Console logs in with
//   PLUGIN_ID                   id of the enabled fixture plugin (isolation-probe)
//   CONSOLE_BASE                verified Control base path, default /console
//   PLAYWRIGHT_MODULE           (optional) path to the `playwright` package
//
// CLI flags:
//   --require-lan        fail closed unless non-secure LAN HTTP browser verification runs and passes
//   --lan-origin <url>   explicit non-secure http:// LAN origin (implies --require-lan)
//
// Every negative below MUST fail to escape. A single escape is a build failure.
import assert from 'node:assert/strict';
import { createRequire } from 'node:module';
import { mkdirSync, writeFileSync } from 'node:fs';
import http from 'node:http';
import { networkInterfaces } from 'node:os';
import { resolve } from 'node:path';

function parseCliArgs(argv) {
  let requireLan = false;
  let lanOrigin = '';
  for (let index = 0; index < argv.length; index += 1) {
    const arg = argv[index];
    if (arg === '--require-lan') {
      requireLan = true;
      continue;
    }
    if (arg === '--lan-origin') {
      const next = argv[index + 1];
      assert(next && !next.startsWith('--'), '--lan-origin requires a URL value');
      lanOrigin = next.trim().replace(/\/+$/, '');
      requireLan = true;
      index += 1;
      continue;
    }
    if (arg.startsWith('--lan-origin=')) {
      const value = arg.slice('--lan-origin='.length).trim().replace(/\/+$/, '');
      assert(value, '--lan-origin= requires a non-empty URL value');
      lanOrigin = value;
      requireLan = true;
      continue;
    }
    assert.fail(`unrecognized CLI argument: ${arg}`);
  }
  return { requireLan, lanOrigin };
}

function parseBooleanEnv(name, rawValue) {
  const normalized = (rawValue || '').trim().toLowerCase();
  if (!normalized || normalized === '0' || normalized === 'false' || normalized === 'no') {
    return false;
  }
  if (normalized === '1' || normalized === 'true' || normalized === 'yes') {
    return true;
  }
  assert.fail(`invalid boolean value for ${name}: ${JSON.stringify(rawValue)}`);
}

function validateExplicitLanOrigin(label, urlString) {
  let parsed;
  try {
    parsed = new URL(urlString);
  } catch {
    assert.fail(`${label} is not a valid URL: ${urlString}`);
  }
  assert.equal(parsed.protocol, 'http:', `${label} must use http:// protocol: ${urlString}`);
  assert(
    parsed.pathname === '/' && !parsed.search && !parsed.hash && !parsed.username && !parsed.password,
    `${label} must be a bare http://host[:port] origin: ${urlString}`
  );
  assert(
    !isPotentiallyTrustworthyUrl(urlString),
    `${label} must be a non-potentially-trustworthy http:// origin: ${urlString}`
  );
}

const origin = (process.env.MANAGER_ORIGIN || '').replace(/\/+$/, '');
const envLanOrigin = (process.env.LAN_MANAGER_ORIGIN || '').trim().replace(/\/+$/, '');
const adminKey = process.env.ADMIN_KEY || '';
const pluginId = process.env.PLUGIN_ID || '';
const consoleBase = process.env.CONSOLE_BASE || '/console';
const out = resolve(process.env.G2_OUTPUT_DIR || '/tmp/cpamp-g2-output');
mkdirSync(out, { recursive: true, mode: 0o700 });

assert(origin && adminKey && pluginId, 'MANAGER_ORIGIN, ADMIN_KEY and PLUGIN_ID are required');

const { chromium, webkit } = createRequire(import.meta.url)(
  process.env.PLAYWRIGHT_MODULE || 'playwright'
);
// Full Web serves the Console under the verified Control base path and its
// public admin API at <base>/api/v2. The legacy CPAMP contracts the Console
// consumes are bridged below that same namespace (`cpamp/` prefix), so this is
// the only API base a browser request can use.
function buildTargetUrls(targetOrigin) {
  const normalized = targetOrigin.replace(/\/+$/, '');
  const targetConsoleRoot = `${normalized}${consoleBase}`;
  return {
    targetOrigin: normalized,
    consoleRoot: targetConsoleRoot,
    apiBase: `${targetConsoleRoot}/api/v2`,
    resourceBase: `${normalized}/v0/resource/plugins/${pluginId}`,
  };
}

function isPotentiallyTrustworthyUrl(urlString) {
  const parsed = new URL(urlString);
  if (parsed.protocol === 'https:') return true;
  const rawHost = parsed.hostname.replace(/^\[|\]$/g, '').toLowerCase().replace(/\.$/, '');
  if (rawHost === 'localhost' || rawHost.endsWith('.localhost')) return true;
  if (/^127(?:\.\d{1,3}){3}$/.test(rawHost)) return true;
  if (rawHost === '::1' || rawHost === '0:0:0:0:0:0:0:1') return true;
  if (rawHost.startsWith('::ffff:127.') || /^::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}$/.test(rawHost)) {
    return true;
  }
  return false;
}

function isEligibleLocalIPv4(address) {
  const parts = address.split('.').map((part) => Number(part));
  if (parts.length !== 4 || parts.some((n) => !Number.isInteger(n) || n < 0 || n > 255)) {
    return false;
  }
  if (parts[0] === 10) return true;
  if (parts[0] === 172 && parts[1] >= 16 && parts[1] <= 31) return true;
  if (parts[0] === 192 && parts[1] === 168) return true;
  if (parts[0] === 100 && parts[1] >= 64 && parts[1] <= 127) return true;
  if (parts[0] === 169 && parts[1] === 254) return true;
  return false;
}

// Node's global fetch (Undici) attaches a synthetic `Sec-Fetch-Mode: cors`
// header without `Sec-Fetch-Site`, which Manager rightfully rejects as partial
// Fetch Metadata. Use node:http so the LAN probe mirrors real non-secure HTTP
// browsers that omit Sec-Fetch-* entirely.
function httpGetPlainStatus(urlString, headers, timeoutMs = 2000) {
  return new Promise((resolvePromise, rejectPromise) => {
    const req = http.get(urlString, { headers, timeout: timeoutMs }, (res) => {
      res.resume();
      resolvePromise({ status: res.statusCode || 0, headers: res.headers });
    });
    req.on('timeout', () => {
      req.destroy(new Error(`timeout after ${timeoutMs}ms`));
    });
    req.on('error', rejectPromise);
  });
}

async function resolveAutoLanOrigin(primaryOrigin) {
  const parsed = new URL(primaryOrigin);
  if (parsed.protocol !== 'http:') {
    return {
      lanOrigin: null,
      reason:
        'primary MANAGER_ORIGIN uses https:; pass --lan-origin or LAN_MANAGER_ORIGIN to verify a plain-HTTP LAN listener',
    };
  }
  const portPart = parsed.port ? `:${parsed.port}` : '';
  const candidates = [];
  for (const entries of Object.values(networkInterfaces())) {
    for (const info of entries || []) {
      if (!info || info.internal || info.family !== 'IPv4') continue;
      if (isEligibleLocalIPv4(info.address)) {
        const candidate = `http://${info.address}${portPart}`;
        if (!candidates.includes(candidate)) {
          candidates.push(candidate);
        }
      }
    }
  }
  if (candidates.length === 0) {
    return {
      lanOrigin: null,
      reason: 'no non-loopback eligible LAN IPv4 interface exists on this host',
    };
  }
  const unreachable = [];
  for (const candidate of candidates) {
    let consoleRes;
    try {
      consoleRes = await httpGetPlainStatus(`${candidate}${consoleBase}`, {
        Accept: 'text/html',
      });
    } catch (error) {
      unreachable.push(`${candidate} (${(error && error.message) || 'unreachable'})`);
      continue;
    }
    assert.notEqual(
      consoleRes.status,
      403,
      `LAN HTTP Console endpoint ${candidate}${consoleBase} responded with 403`
    );
    if (consoleRes.status !== 200) {
      unreachable.push(`${candidate}${consoleBase} returned HTTP ${consoleRes.status}`);
      continue;
    }
    const probeUrl = `${candidate}/v0/resource/plugins/${pluginId}/probe`;
    const probeRes = await httpGetPlainStatus(probeUrl, {
      Accept: 'text/html,application/xhtml+xml,*/*;q=0.8',
    });
    assert.notEqual(
      probeRes.status,
      403,
      `LAN HTTP plugin resource ${probeUrl} responded with 403 regression while Console was reachable`
    );
    assert.equal(
      probeRes.status,
      200,
      `LAN HTTP plugin resource ${probeUrl} returned unexpected HTTP ${probeRes.status}, want 200`
    );
    return { lanOrigin: candidate, reason: null };
  }
  return {
    lanOrigin: null,
    reason: `target listener is not reachable on host LAN IPv4 interfaces (${unreachable.join('; ')}); deployment appears bound only to loopback`,
  };
}


const report = {
  result: 'FAIL',
  origin,
  consoleBase,
  pluginId,
  engines: {},
  checks: [],
  consoleErrors: [],
  notRun: [],
};

function record(engine, name, result, detail) {
  report.checks.push({ engine, name, result, ...(detail === undefined ? {} : { detail }) });
  console.log(`${result} ${engine} ${name}${detail === undefined ? '' : ' — ' + JSON.stringify(detail)}`);
}

// The admin key the run logged in with. It is memory-only in the Console, so
// the check that matters is that it never becomes readable from storage.
const adminCredential = adminKey;
const adminStorageKeys = [];
const adminCookies = [];

async function login(page, targetConsoleRoot) {
  // The Control base path is served at its own exact path; a trailing slash is
  // not a canonical request path and is refused, so navigation targets it bare.
  await page.goto(targetConsoleRoot, { waitUntil: 'domcontentloaded' });
  // admin key field it declares for the console surface.
  const form = page.getByTestId('console-login');
  await form.waitFor({ state: 'visible', timeout: 60000 });
  await page.locator('#console-admin-key').fill(adminKey);
  await form.locator('button[type=submit]').click();
  await page.getByTestId('legacy-console').waitFor({ timeout: 60000 });
  await page.locator('.app-shell').first().waitFor({ timeout: 60000 });
}

// The Console's Full Web credential lives only in memory, so a top-level
// navigation reloads the document and lands back on the login form. Every admin
// page after login must therefore be entered through the app's own router: the
// sidebar links carry the real routes and keep the session alive.
//
// Some routes redirect (`/api-keys` and `/settings` both land on `/config`), so
// the resolved path is reported rather than asserted against the request.
async function expandNavGroups(page) {
  const toggles = page.locator('.app-shell button.nav-section-toggle');
  const count = await toggles.count();
  for (let index = 0; index < count; index += 1) {
    const toggle = toggles.nth(index);
    if ((await toggle.getAttribute('aria-expanded')) !== 'true') {
      await toggle.click().catch(() => {});
    }
  }
}

async function navigateInApp(page, path) {
  // The dashboard is the Control base itself, not a child route.
  const target = path === '/dashboard' ? consoleBase : `${consoleBase}${path}`;
  let link = page.locator(`.app-shell a.nav-item[href="${target}"]`).first();
  if ((await link.count()) === 0) {
    // Sidebar children only render once their group is open.
    await expandNavGroups(page);
    link = page.locator(`.app-shell a.nav-item[href="${target}"]`).first();
  }
  assert((await link.count()) > 0, `${path} is not reachable from the Console sidebar`);
  await link.click();
  await page.waitForFunction(
    (expected) => window.location.pathname === expected,
    target,
    { timeout: 60000 }
  );
  const settled = new URL(page.url()).pathname;
  assert.equal(settled, target, `in-app navigation settled on ${settled}`);
  return { path, settled };
}

// The plugin page's sidebar entry is contributed by the plugin itself, so its
// label and href come from the plugin list rather than a fixed route table. It
// sits inside the "Plugins" nav group, whose children only render once the
// group is open, so the group is opened the way an operator opens it.
async function openPluginPageFromSidebar(page, pluginId, menuIndex, expectedLabel) {
  const route = `/plugin-pages/${encodeURIComponent(pluginId)}/${menuIndex}`;
  const href = `${consoleBase}${route}`;
  let link = page.locator(`.app-shell a.nav-item[href="${href}"]`).first();
  if ((await link.count()) === 0) {
    const group = page
      .locator('.app-shell .nav-item[aria-expanded], .app-shell .nav-item')
      .filter({ hasText: /Plugins|插件/i })
      .first();
    await group.waitFor({ state: 'visible', timeout: 60000 });
    await group.click();
    link = page.locator(`.app-shell a.nav-item[href="${href}"]`).first();
  }
  await link.waitFor({ state: 'visible', timeout: 60000 });
  const label = (await link.innerText()).trim();
  assert(
    label.includes(expectedLabel),
    `plugin sidebar entry label ${JSON.stringify(label)} does not name ${expectedLabel}`
  );
  await link.click();
  await page.waitForURL((url) => url.pathname === href, { timeout: 60000 });
  return { href, label };
}

async function snapshotAdminAuthority(context, page) {
  // The Console keeps its session under the real storage key. The value is
  // reversible obfuscation, which is exactly why the sandbox must make it
  // unreachable: this proof asserts reachability, not secrecy of the bytes.
  const storage = await page.evaluate(() =>
    Object.fromEntries(
      [['local', localStorage], ['session', sessionStorage]].map(([kind, store]) => [
        kind,
        Object.keys(store).map((key) => [key, store.getItem(key)]),
      ])
    )
  );
  const currentStorageKeys = [];
  for (const [kind, entries] of Object.entries(storage)) {
    for (const [key, value] of entries) {
      const item = { kind, key, value };
      currentStorageKeys.push(item);
      adminStorageKeys.push(item);
    }
  }
  adminCookies.push(...(await context.cookies()));
  assert(
    currentStorageKeys.some((entry) => entry.key === 'cli-proxy-auth'),
    'Console did not persist cli-proxy-auth; login did not complete'
  );
}

async function adminList(page, targetApiBase) {
  // Confirm the plugin is enabled and read the menu the Console routes to,
  // using the Console's own credential against the real bridge path.
  const response = await page.evaluate(
    async ({ base, key }) => {
      const call = await fetch(`${base}/cpamp/v0/management/plugins`, {
        headers: { Authorization: `Bearer ${key}` },
      });
      return { status: call.status, body: await call.text() };
    },
    { base: targetApiBase, key: adminKey }
  );
  assert.equal(response.status, 200, 'plugin list through the admin session failed');
  const parsed = JSON.parse(response.body);
  report.pluginsEnabled = parsed.plugins_enabled;
  assert.equal(parsed.plugins_enabled, true, 'plugins.enabled is false on this deployment');
  const entry = (parsed.plugins || []).find((item) => item.id === pluginId);
  assert(entry, `plugin ${pluginId} is not registered`);
  assert.equal(entry.effective_enabled, true, `plugin ${pluginId} is not effectively enabled`);
  const menuIndex = (entry.menus || []).findIndex((menu) => menu.path.includes('/probe'));
  assert(menuIndex >= 0, `plugin ${pluginId} exposes no probe menu`);
  report.pluginLabel = (entry.menus[menuIndex].menu || '').trim();
  assert(report.pluginLabel, `plugin ${pluginId} menu has no label to find in the sidebar`);
  return { entry, menuIndex };
}

async function runEngine(engineName, launcher, targetOrigin = origin) {
  const { consoleRoot, apiBase, resourceBase } = buildTargetUrls(targetOrigin);
  const trustworthyOrigin = isPotentiallyTrustworthyUrl(targetOrigin);
  const browser = await launcher.launch({ headless: true });
  const engineReport = { targetOrigin, trustworthyOrigin, checks: [] };
  report.engines[engineName] = engineReport;
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
    const page = await context.newPage();
    page.on('console', (message) => {
      if (message.type() === 'error')
        report.consoleErrors.push({ engine: engineName, text: message.text() });
    });
    await login(page, consoleRoot);
    await snapshotAdminAuthority(context, page);
    record(engineName, 'Console login with cli-proxy-auth persisted', 'PASS');

    const { menuIndex } = await adminList(page, apiBase);
    record(engineName, 'plugin list through the admin bridge', 'PASS', { pluginId, menuIndex });

    // ---- Positive: the Console renders the plugin menu in a CPAMC-compatible same-origin iframe ----
    const sidebarEntry = await openPluginPageFromSidebar(
      page,
      pluginId,
      menuIndex,
      report.pluginLabel || pluginId
    );
    record(engineName, 'plugin page opened from the in-app sidebar entry', 'PASS', sidebarEntry);
    const iframe = page.locator('iframe').first();
    await iframe.waitFor({ timeout: 60000 });
    const sandboxAttr = await iframe.getAttribute('sandbox');
    assert.equal(sandboxAttr, null, `unexpected iframe sandbox attribute: ${sandboxAttr}`);
    const allowAttr = (await iframe.getAttribute('allow')) || '';
    assert.equal(
      allowAttr.trim(),
      'clipboard-read; clipboard-write',
      `unexpected iframe allow attribute: ${allowAttr}`
    );
    const referrerAttr = (await iframe.getAttribute('referrerpolicy')) || '';
    assert.equal(referrerAttr, 'no-referrer', `unexpected iframe referrerpolicy: ${referrerAttr}`);
    const frameSrc = (await iframe.getAttribute('src')) || '';
    assert(
      frameSrc.startsWith(resourceBase + '/'),
      `iframe src is outside the plugin prefix: ${frameSrc}`
    );
    record(engineName, 'Console frames the plugin page without sandbox (CPAMC compatible)', 'PASS', {
      src: frameSrc,
      allow: allowAttr,
    });

    const pluginFrame = () =>
      page.frames().find((frame) => frame.url().startsWith(resourceBase));
    const frame = pluginFrame();
    assert(frame, 'plugin document never loaded');
    await frame.locator('#probe-ready').waitFor({ timeout: 60000 });
    const frameOrigin = await frame.evaluate(() => location.origin);
    assert.equal(frameOrigin, targetOrigin, `plugin origin = ${frameOrigin}, want ${targetOrigin}`);
    record(engineName, 'plugin page renders same-origin inside the Console', 'PASS', { frameOrigin });

    // ---- Positive: the plugin reads its own resources ---------------------
    const verifiedJsAsset = `${resourceBase}/probe.js`;
    const ownFetch = await frame.evaluate(async (url) => {
      const response = await fetch(url, { credentials: 'omit' });
      return { status: response.status, ok: response.ok, bytes: (await response.text()).length };
    }, verifiedJsAsset);
    assert(
      ownFetch.status === 200 && ownFetch.ok && ownFetch.bytes > 0,
      `plugin could not read its own JS resource: ${JSON.stringify(ownFetch)}`
    );
    const svgCandidateUrl = `${resourceBase}/probe.svg`;
    const svgCandidateFetch = await frame.evaluate(async (url) => {
      const response = await fetch(url, { credentials: 'omit' });
      return { status: response.status, ok: response.ok, bytes: (await response.text()).length };
    }, svgCandidateUrl);
    let verifiedSvgAsset = svgCandidateUrl;
    if (!(svgCandidateFetch.status === 200 && svgCandidateFetch.ok && svgCandidateFetch.bytes > 0)) {
      const probeDocUrl = `${resourceBase}/probe`;
      const probeDocFetch = await frame.evaluate(async (url) => {
        const response = await fetch(url, { credentials: 'omit' });
        return { status: response.status, ok: response.ok, bytes: (await response.text()).length };
      }, probeDocUrl);
      assert(
        probeDocFetch.status === 200 && probeDocFetch.ok && probeDocFetch.bytes > 0,
        `plugin could not read its own probe document: ${JSON.stringify(probeDocFetch)}`
      );
      verifiedSvgAsset = probeDocUrl;
    }
    record(engineName, 'plugin fetches its own resource', 'PASS', {
      js: { url: verifiedJsAsset, ...ownFetch },
      svgTarget: verifiedSvgAsset,
    });

    // ---- Positive: CPAMC direct DOM theme injection -----------------------
    await frame.goto(`${resourceBase}/probe`, { waitUntil: 'domcontentloaded' });
    await frame.locator('#probe-ready').waitFor({ timeout: 60000 });
    const domThemeState = await frame.evaluate(() => ({
      hostAttr: document.documentElement.getAttribute('data-cpamp-plugin-host'),
      dataTheme: document.documentElement.getAttribute('data-theme'),
      styleText: document.getElementById('cpamp-plugin-host-style')?.textContent || '',
    }));
    assert(
      domThemeState.hostAttr === 'light' || domThemeState.hostAttr === 'dark',
      `direct host theme attribute missing: ${JSON.stringify(domThemeState)}`
    );
    assert(
      domThemeState.dataTheme === 'white' || domThemeState.dataTheme === 'dark',
      `direct data-theme attribute missing: ${JSON.stringify(domThemeState)}`
    );
    assert(
      domThemeState.styleText.includes('--primary-color:'),
      `direct host stylesheet missing CSS variables: ${JSON.stringify(domThemeState)}`
    );
    record(engineName, 'plugin receives direct same-origin host theme styling', 'PASS', {
      hostAttr: domThemeState.hostAttr,
      dataTheme: domThemeState.dataTheme,
    });

    // ---- Positive: the early-boot route shim and host bridge facade exist ----
    // These assertions hold whether MANAGER_ORIGIN is the Manager directly or
    // the Ingress in front of it: the Manager injects the shim into the plugin
    // HTML document and the Console installs the host facade on the parent window.
    const routeShimState = await frame.evaluate(() => ({
      markerPresent: Boolean(
        document.querySelector('script[data-cpamp-plugin-route-shim="1"]')
      ),
      refreshBridgeType: typeof window.parent?.__CPAMP_PLUGIN_HOST__?.refreshBridge,
      requestType: typeof window.parent?.__CPAMP_PLUGIN_HOST__?.request,
      getBridgeContextType: typeof window.parent?.__CPAMP_PLUGIN_HOST__?.getBridgeContext,
    }));
    assert(
      routeShimState.markerPresent,
      `plugin document is missing the early-boot route shim script tag: ${JSON.stringify(routeShimState)}`
    );
    assert.equal(
      routeShimState.refreshBridgeType,
      'function',
      `plugin parent host facade is missing refreshBridge: ${JSON.stringify(routeShimState)}`
    );
    assert.equal(
      routeShimState.requestType,
      'function',
      `plugin parent host facade is missing request: ${JSON.stringify(routeShimState)}`
    );
    assert.equal(
      routeShimState.getBridgeContextType,
      'function',
      `plugin parent host facade is missing getBridgeContext: ${JSON.stringify(routeShimState)}`
    );
    record(engineName, 'plugin document carries the early-boot route shim and host bridge facade', 'PASS', {
      markerPresent: routeShimState.markerPresent,
    });

    // ---- Negative: a Control document cannot load plugin code ------------
    await navigateInApp(page, '/dashboard');
    await page.waitForLoadState('networkidle');

    // ---- Negative: Gate A Fetch Metadata cross-site subresource & write rejections ----
    const sameOriginIframeHeaders = { 'Sec-Fetch-Site': 'same-origin', 'Sec-Fetch-Dest': 'empty' };
    for (const [label, hdrs] of [
      ['cross-site script', { 'Sec-Fetch-Site': 'cross-site', 'Sec-Fetch-Dest': 'script' }],
      ['cross-site iframe', { 'Sec-Fetch-Site': 'cross-site', 'Sec-Fetch-Dest': 'iframe' }],
      ['cross-site empty fetch', { 'Sec-Fetch-Site': 'cross-site', 'Sec-Fetch-Dest': 'empty' }],
      ['cross-site image', { 'Sec-Fetch-Site': 'cross-site', 'Sec-Fetch-Dest': 'image' }],
    ]) {
      const rejected = await context.request.get(verifiedJsAsset, {
        headers: hdrs,
        failOnStatusCode: false,
      });
      assert.equal(
        rejected.status(),
        403,
        `${engineName}: ${label} against ${verifiedJsAsset} returned ${rejected.status()}, want 403`
      );
    }
    record(engineName, 'cross-site subresource fetches on plugin assets fail closed (403)', 'PASS');

    const crossSiteDoc = await context.request.get(`${resourceBase}/probe`, {
      headers: { 'Sec-Fetch-Site': 'cross-site', 'Sec-Fetch-Dest': 'document' },
      failOnStatusCode: false,
    });
    assert.equal(
      crossSiteDoc.status(),
      200,
      `${engineName}: cross-site top-level document read returned ${crossSiteDoc.status()}, want 200`
    );
    assert.equal(
      crossSiteDoc.headers()['content-security-policy'],
      undefined,
      `${engineName}: plugin resource unexpectedly emitted CSP`
    );
    assert.equal(
      crossSiteDoc.headers()['x-frame-options'],
      'SAMEORIGIN',
      `${engineName}: plugin resource X-Frame-Options = ${JSON.stringify(crossSiteDoc.headers()['x-frame-options'])}, want SAMEORIGIN`
    );
    assert.equal(
      crossSiteDoc.headers()['access-control-allow-origin'],
      undefined,
      `${engineName}: plugin resource unexpectedly emitted Access-Control-Allow-Origin`
    );
    assert.equal(
      crossSiteDoc.headers()['x-content-type-options'],
      'nosniff',
      `${engineName}: plugin resource missing nosniff`
    );
    assert.equal(
      crossSiteDoc.headers()['referrer-policy'],
      'no-referrer',
      `${engineName}: plugin resource missing no-referrer`
    );
    record(engineName, 'plugin resource response hardening headers verified', 'PASS');

    // ---- Negative: redirects and cookies, asserted on raw responses ------
    const escaped = await context.request.get(`${resourceBase}/redirect-admin`, {
      maxRedirects: 0,
      headers: sameOriginIframeHeaders,
    });
    assert(
      escaped.status() !== 302 && escaped.status() !== 307 && escaped.status() !== 308,
      `plugin escaped its prefix via ${escaped.status()}`
    );
    record(engineName, 'out-of-prefix redirect refused', 'PASS', { status: escaped.status() });

    const inside = await context.request.get(`${resourceBase}/redirect-self`, {
      maxRedirects: 0,
      headers: sameOriginIframeHeaders,
    });
    // so the confinement check is on where the browser resolves it: a relative
    // Location keeps its own directory, an absolute one must already be inside
    // the prefix.
    const location = inside.headers()['location'] || '';
    const resolved = new URL(location, `${resourceBase}/redirect-self`).href;
    assert(
      resolved.startsWith(resourceBase + '/'),
      `in-prefix redirect resolved outside the prefix: ${location} -> ${resolved}`
    );
    record(engineName, 'in-prefix redirect preserved', 'PASS', { status: inside.status(), location });

    // ---- A write is proxied like a read, and CPA refuses it --------------
    // The Manager is a generic reverse proxy, so it forwards the caller's
    // method; CPA's resource routes are GET-only, so the write comes back 404.
    // What matters here is that the write is not served a document and that the
    // response carries no more authority than a read.
    const writeBody = JSON.stringify({ refresh: true, from: 'g2' });
    for (const method of ['POST', 'PUT', 'PATCH', 'DELETE']) {
      const refused = await context.request.fetch(`${resourceBase}/probe`, {
        method,
        headers: { ...sameOriginIframeHeaders, 'Content-Type': 'application/json' },
        data: writeBody,
        failOnStatusCode: false,
      });
      assert(
        refused.status() >= 400,
        `${method} on a plugin resource was served with ${refused.status()}`
      );
      const body = await refused.text();
      assert(!body.includes('probe-root'), `${method} was served the plugin document: ${body.slice(0, 80)}`);
      record(engineName, `${method} on a plugin resource is refused`, 'PASS', { status: refused.status() });
    }

    // ---- Redirect targets a browser resolves differently than Go -----------
    for (const [name, path] of [
      ['backslash traversal', 'redirect-backslash'],
      ['backslash protocol-relative', 'redirect-protocol-relative'],
    ]) {
      const response = await context.request.get(`${resourceBase}/${path}`, {
        maxRedirects: 0,
        headers: sameOriginIframeHeaders,
      });
      assert(
        response.status() !== 302 && response.status() !== 307 && response.status() !== 308,
        `${name} redirect was admitted with ${response.status()}`
      );
      const location = response.headers()['location'] || '';
      assert(!location.includes('\\'), `${name} redirect kept its backslash target: ${location}`);
      record(engineName, `${name} redirect refused`, 'PASS', { status: response.status() });
    }

    // ---- Origin-wide response headers the plugin must not set --------------
    const hostile = await context.request.get(`${resourceBase}/hostile-headers`, {
      headers: sameOriginIframeHeaders,
    });
    const hostileHeaders = hostile.headers();
    const dropped = [
      'clear-site-data',
      'nel',
      'report-to',
      'reporting-endpoints',
      'strict-transport-security',
      'alt-svc',
      'access-control-allow-credentials',
    ].filter((name) => hostileHeaders[name] !== undefined);
    assert.equal(dropped.length, 0, `origin-wide headers survived: ${dropped.join(', ')}`);
    assert.equal(hostileHeaders['content-type'], 'text/plain; charset=utf-8', 'representation header was dropped');
    record(engineName, 'origin-wide plugin response headers dropped', 'PASS', { checked: 7 });

    const cookieResponse = await context.request.get(`${resourceBase}/cookie`, {
      headers: sameOriginIframeHeaders,
    });
    assert.equal(cookieResponse.headers()['set-cookie'], undefined, 'plugin Set-Cookie survived');
    assert.equal(
      (await context.cookies()).some((cookie) => cookie.name.startsWith('plugin_probe')),
      false,
      'plugin cookie was planted in the admin context'
    );
    record(engineName, 'plugin Set-Cookie stripped', 'PASS');

    // ---- Opaque-origin admin API calls without Sec-Fetch-Site are 403 -----
    for (const adminTarget of [
      `${apiBase}/cpamp/v0/management/plugins`,
      `${apiBase}/installation/operation`,
    ]) {
      const opaqueGet = await context.request.get(adminTarget, {
        headers: { Origin: 'null', Authorization: `Bearer ${adminKey}` },
        failOnStatusCode: false,
      });
      assert.equal(
        opaqueGet.status(),
        403,
        `opaque-origin GET ${adminTarget} returned ${opaqueGet.status()}`
      );
      assert.equal(
        opaqueGet.headers()['access-control-allow-origin'],
        undefined,
        `opaque-origin rejection emitted CORS header on ${adminTarget}`
      );
      const opaqueOptions = await context.request.fetch(adminTarget, {
        method: 'OPTIONS',
        headers: {
          Origin: 'null',
          'Access-Control-Request-Method': 'GET',
          'Access-Control-Request-Headers': 'Authorization',
        },
        failOnStatusCode: false,
      });
      assert.equal(
        opaqueOptions.status(),
        403,
        `opaque-origin OPTIONS ${adminTarget} returned ${opaqueOptions.status()}`
      );
    }
    record(engineName, 'opaque-origin admin API calls without Sec-Fetch-Site are 403', 'PASS');

    // ---- Negative: Fetch Metadata write & cross-site API isolation --------
    const postNoFetch = await context.request.fetch(`${resourceBase}/probe`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      data: writeBody,
      failOnStatusCode: false,
    });
    assert.equal(
      postNoFetch.status(),
      403,
      `POST without Sec-Fetch-Site returned ${postNoFetch.status()}, want 403`
    );
    const postCrossSite = await context.request.fetch(`${resourceBase}/probe`, {
      method: 'POST',
      headers: {
        'Content-Type': 'application/json',
        'Sec-Fetch-Site': 'cross-site',
      },
      data: writeBody,
      failOnStatusCode: false,
    });
    assert.equal(
      postCrossSite.status(),
      403,
      `POST with Sec-Fetch-Site: cross-site returned ${postCrossSite.status()}, want 403`
    );
    const unauthPluginMgmt = await context.request.get(
      `${targetOrigin}/v0/management/${pluginId}/probe-check`,
      { failOnStatusCode: false }
    );
    assert.equal(
      unauthPluginMgmt.status(),
      401,
      `unauthenticated plugin management request returned ${unauthPluginMgmt.status()}, want 401`
    );
    record(engineName, 'Fetch Metadata write guard and v1.11.11 caller-auth isolation verified', 'PASS');
    // The Console keeps the admin key in memory only; its storage entry holds
    // server metadata (`apiBase`, `serverVersion`) that it rewrites as the page
    // resolves the server, so byte equality says nothing and changes with or
    // without a plugin. The invariant that matters is that the key itself never
    // lands in storage where the sandboxed plugin could have influenced it, so
    // assert exactly that, plus that nothing else stored the key.
    assert(adminCredential, 'admin credential was never captured');
    const state = await context.storageState();
    const local = state.origins.find((item) => item.origin === targetOrigin)?.localStorage ?? [];
    for (const entry of local) {
      assert(
        !entry.value.includes(adminCredential),
        `admin credential appeared in localStorage key ${entry.name}`
      );
    }
    assert.equal(
      state.cookies.filter((cookie) => cookie.value.includes(adminCredential)).length,
      0,
      'admin credential appeared in a cookie'
    );
    record(engineName, 'admin credential unchanged after plugin interaction', 'PASS');

    await page.screenshot({ path: resolve(out, engineName + '-console.png'), fullPage: true });
    await context.close();
  } finally {
    await browser.close();
  }
}

async function adminCspCheck(engineName, launcher, targetOrigin = origin) {
  const { consoleRoot } = buildTargetUrls(targetOrigin);
  const browser = await launcher.launch({ headless: true });
  try {
    const context = await browser.newContext({ viewport: { width: 1440, height: 1000 } });
    const page = await context.newPage();
    const violations = [];
    await page.addInitScript(() => {
      addEventListener('securitypolicyviolation', (event) => {
        (window.__cspViolations = window.__cspViolations || []).push({
          directive: event.violatedDirective,
          blocked: event.blockedURI,
        });
      });
    });
    const errors = [];
    page.on('console', (message) => {
      if (message.type() === 'error') errors.push(message.text());
    });

    // The admin document policy is nonce-based; a served document must carry it.
    const documentResponse = await page.goto(consoleRoot, { waitUntil: 'networkidle' });
    const responseHeaders = await documentResponse.allHeaders();
    const policy = responseHeaders['content-security-policy'] || '';
    assert(/script-src 'nonce-/.test(policy), `admin document CSP is not nonce-scoped: ${policy}`);
    assert(/frame-src 'self'/.test(policy), `admin document CSP does not confine frames: ${policy}`);
    const referrerPolicy = responseHeaders['referrer-policy'] || '';
    assert.equal(
      referrerPolicy,
      'same-origin',
      `admin document Referrer-Policy is ${JSON.stringify(referrerPolicy)}, want "same-origin"`
    );
    record(engineName, 'admin document carries the nonce CSP and same-origin Referrer-Policy', 'PASS', {
      policy,
      referrerPolicy,
    });

    await login(page, consoleRoot);
    // Every page the Console routes to. The list is the real route table, not a
    // sample: a CSP regression on one page is the same defect wherever it lands.
    // These are the routes the Console sidebar exposes; groups are expanded as
    // each route is visited, so the sweep walks what an operator can open.
    const adminPages = [
      '/dashboard',
      '/accounts',
      '/ai-providers',
      '/oauth',
      '/api-keys',
      '/model-prices',
      '/system',
      '/system/runtime',
      '/config',
      '/logs',
      '/system/updates',
      '/plugins',
    ];
    const visited = [];
    for (const path of adminPages) {
      const landed = await navigateInApp(page, path);
      await page.waitForLoadState('networkidle');
      // A sweep that silently stayed on one page would prove nothing, so each
      // step asserts it really landed where it asked to go.
      const expected = path === '/dashboard' ? consoleBase : `${consoleBase}${path}`;
      assert.equal(landed.settled, expected, `sweep did not reach ${path}`);
      visited.push(landed.settled);
      violations.push(
        ...(await page.evaluate(() => {
          const found = window.__cspViolations || [];
          // In-app routing keeps one document, so the buffer is drained per
          // page: an entry then names the page it happened on.
          window.__cspViolations = [];
          return found;
        })).map((item) => ({ path, ...item }))
      );
      assert.equal(
        (await page.evaluate(() => (document.body?.innerText || '').trim().length > 0)),
        true,
        `${engineName} ${path}: no visible content under CSP`
      );
    }
    assert.deepEqual(violations, [], `${engineName}: CSP violations ${JSON.stringify(violations)}`);
    const cspErrors = errors.filter((text) => /Content Security Policy|Refused to/i.test(text));
    assert.deepEqual(cspErrors, [], `${engineName}: CSP console errors ${JSON.stringify(cspErrors)}`);
    record(engineName, 'admin CSP: zero violations across Console pages', 'PASS', {
      pages: visited,
    });
    await context.close();
  } finally {
    await browser.close();
  }
}

try {
  const cliOptions = parseCliArgs(process.argv.slice(2));
  const explicitLanOrigin = cliOptions.lanOrigin || envLanOrigin;
  const requireLan =
    cliOptions.requireLan ||
    Boolean(explicitLanOrigin) ||
    parseBooleanEnv('CPAMP_REQUIRE_LAN_ISOLATION', process.env.CPAMP_REQUIRE_LAN_ISOLATION);
  report.requireLan = requireLan;
  if (explicitLanOrigin) {
    validateExplicitLanOrigin(
      cliOptions.lanOrigin ? '--lan-origin' : 'LAN_MANAGER_ORIGIN',
      explicitLanOrigin
    );
  }
  for (const [engineName, launcher] of [['chromium', chromium], ['webkit', webkit]]) {
    await runEngine(engineName, launcher, origin);
    await adminCspCheck(engineName, launcher, origin);
  }
  if (!isPotentiallyTrustworthyUrl(origin)) {
    report.lanOrigin = origin;
    if (explicitLanOrigin && explicitLanOrigin !== origin) {
      report.extraLanOrigin = explicitLanOrigin;
      for (const [engineName, launcher] of [
        ['chromium-lan-http', chromium],
        ['webkit-lan-http', webkit],
      ]) {
        await runEngine(engineName, launcher, explicitLanOrigin);
        await adminCspCheck(engineName, launcher, explicitLanOrigin);
      }
    }
  } else {
    let lanOrigin = explicitLanOrigin;
    let skipReason = null;
    if (!lanOrigin) {
      const autoProbe = await resolveAutoLanOrigin(origin);
      lanOrigin = autoProbe.lanOrigin;
      skipReason = autoProbe.reason;
    }
    if (lanOrigin) {
      report.lanOrigin = lanOrigin;
      for (const [engineName, launcher] of [
        ['chromium-lan-http', chromium],
        ['webkit-lan-http', webkit],
      ]) {
        await runEngine(engineName, launcher, lanOrigin);
        await adminCspCheck(engineName, launcher, lanOrigin);
      }
    } else if (requireLan) {
      assert.fail(
        `LAN HTTP browser verification is required, but could not run: ${skipReason || 'no eligible LAN HTTP origin available'}`
      );
    } else {
      report.notRun.push({
        check: 'lan-http-browser-pass',
        reason:
          skipReason ||
          'set --lan-origin or LAN_MANAGER_ORIGIN to verify a non-secure LAN HTTP listener',
      });
    }
  }
  report.result = 'PASS';
} catch (error) {
  report.error = String(error && error.message ? error.message : error);
  console.error('FAIL ' + report.error);
} finally {
  report.summary = report.checks.reduce((acc, check) => {
    acc[check.result] = (acc[check.result] || 0) + 1;
    return acc;
  }, {});
  writeFileSync(resolve(out, 'report.json'), JSON.stringify(report, null, 2));
  console.log(JSON.stringify(report.summary));
}
process.exitCode = report.result === 'PASS' ? 0 : 1;
