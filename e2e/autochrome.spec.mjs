// Game parts while Chrome is closed (user request, 7 Dec: "if Chrome isn't open
// the download won't start"). SwiftGet starts Chrome by itself, without a
// window; the extension opens the host pages in one minimized window of its
// own, and every part downloads. No browser is open for the parts at the start.
import { test, expect, chromium } from '@playwright/test';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';
import { testExtension } from './extcopy.mjs';

const ROOT = path.resolve(import.meta.dirname, '..');
const HARNESS = path.join(ROOT, 'build', 'uiharness.exe');
const SITE_EXE = path.join(ROOT, 'build', 'testsite.exe');
let EXT; // the test copy (extcopy.mjs)
const OUT = path.join(ROOT, 'test-output');
const PORT = Number(process.env.SWIFTGET_PORT_SITE); // chosen in playwright.config
const UI = Number(process.env.SWIFTGET_PORT_AUTO_UI);
const CATCH = 7794;
const CDP = 7795;
const SITE = `http://127.0.0.1:${PORT}`;
const ALIAS = 'sgauto-browser.exe'; // its own name: SwiftGet looks for it running, and the tests close only it
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function autoBrowser() {
  const exe = chromium.executablePath();
  const alias = path.join(path.dirname(exe), ALIAS);
  if (!fs.existsSync(alias)) fs.linkSync(exe, alias);
  return alias;
}
function aliasPids() {
  const r = spawnSync('tasklist', ['/FI', `IMAGENAME eq ${ALIAS}`, '/FO', 'CSV', '/NH'], { encoding: 'utf8' });
  return [...r.stdout.matchAll(/^"[^"]+","(\d+)"/gm)].map((m) => m[1]);
}
function closeAlias() {
  for (const pid of aliasPids()) spawnSync('taskkill', ['/PID', pid, '/T', '/F']);
}
async function waitHttp(url, ms = 15000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    try { const r = await fetch(url); if (r.ok) return; } catch { /* not up yet */ }
    await sleep(100);
  }
  throw new Error('not reachable: ' + url);
}
async function sha(file) {
  const h = crypto.createHash('sha256');
  await new Promise((res, rej) => fs.createReadStream(file).on('data', (d) => h.update(d)).on('end', res).on('error', rej));
  return h.digest('hex');
}

let site, harness, exited, work, browser, ui;

test.beforeAll(async () => {
  for (const f of [HARNESS, SITE_EXE]) if (!fs.existsSync(f)) throw new Error('Build first: missing ' + f);
  closeAlias();
  work = path.join(OUT, 'auto-' + Date.now());
  fs.mkdirSync(path.join(work, 'data'), { recursive: true });
  EXT = testExtension(work, CATCH);
  fs.writeFileSync(path.join(work, 'data', 'settings.json'), JSON.stringify({
    downloadDir: path.join(work, 'dl'), connections: 8, maxActive: 3, scanFiles: false, askWhere: false, welcomed: true,
  }));
  site = spawn(SITE_EXE, ['-port', String(PORT)], { stdio: 'ignore' });
  await waitHttp(`${SITE}/sha/1`);

  // A Chrome profile with the extension, told to use the test port; then Chrome is closed.
  const prof = path.join(work, 'chrome-profile');
  const ctx = await chromium.launchPersistentContext(prof, {
    executablePath: autoBrowser(),
    args: [`--disable-extensions-except=${EXT}`, `--load-extension=${EXT}`],
  });
  let [sw] = ctx.serviceWorkers();
  if (!sw) sw = await ctx.waitForEvent('serviceworker');
  await sw.evaluate((port) => chrome.storage.local.set({ ports: [port] }), CATCH);
  await ctx.close();
  await expect.poll(() => aliasPids().length, { timeout: 15000 }).toBe(0);

  const chromeArgs = [autoBrowser(), `--user-data-dir=${prof}`, `--disable-extensions-except=${EXT}`, `--load-extension=${EXT}`,
    '--no-first-run', '--no-default-browser-check', `--remote-debugging-port=${CDP}`];
  harness = spawn(HARNESS, ['-port', String(UI), '-catch', String(CATCH), '-filehosts', 'localhost', '-data', path.join(work, 'data'),
    '-front', path.join(ROOT, 'frontend', 'dist'), '-startchrome', chromeArgs.join('|')], { stdio: 'ignore' });
  exited = new Promise((r) => harness.once('exit', r));
  await waitHttp(`http://127.0.0.1:${UI}/style.css`);
  browser = await chromium.launch(); // the window under test (a plain test browser, not the one SwiftGet starts)
  ui = await browser.newPage({ viewport: { width: 1180, height: 760 } });
  await ui.addInitScript(() => localStorage.setItem('groupsOpenAll', '1'));
  await ui.goto(`http://127.0.0.1:${UI}/`);
  await ui.waitForSelector('#btnAdd');
});

test.afterAll(async () => {
  if (browser) await browser.close().catch(() => {});
  try { await fetch(`http://127.0.0.1:${UI}/quit`, { method: 'POST' }); } catch { /* gone */ }
  if (harness) await Promise.race([exited, sleep(20000).then(() => harness.kill())]);
  closeAlias();
  if (site) site.kill();
});

test('Chrome closed: SwiftGet starts it without a window and every game part downloads', async () => {
  expect(aliasPids()).toEqual([]);
  // Settings > Chrome has the switch, on by default.
  await ui.click('#btnSettings');
  await ui.click('#sp-chrome');
  await expect(ui.locator('#setAutoChrome')).toBeChecked();
  await ui.screenshot({ path: path.join(OUT, 'auto-1-setting.png') });
  await ui.keyboard.press('Escape');

  await ui.click('#btnMore'); await ui.click('#btnParts');
  await ui.fill('#grabLink', `${SITE}/paste/#secret-key`);
  await ui.locator('#grabLink').press('Enter');
  await expect(ui.locator('#gParts')).toBeVisible({ timeout: 60000 });
  const set = ui.locator('.gset').first();
  await set.locator('#gPartsEnglish').click();
  const folder = path.join(work, 'Tea Quest');
  await ui.fill('#gSetFolder0', folder);
  await ui.click('#gPartsGo0');
  await expect(ui.locator('#gPartsResult')).toContainText('6 parts of Tea Quest added');
  await ui.click('#gDone');

  // SwiftGet starts the browser by itself.
  await expect.poll(() => aliasPids().length, { timeout: 30000 }).toBeGreaterThan(0);
  const names = ['Tea_Quest_--_fitgirl-repacks.site_--_.part1.rar', 'Tea_Quest_--_fitgirl-repacks.site_--_.part2.rar',
    'Tea_Quest_--_fitgirl-repacks.site_--_.part3.rar', 'Tea_Quest_--_fitgirl-repacks.site_--_.part4.rar',
    'fg-selective-english.bin', 'fg-optional-bonus.bin'];
  const row = (n) => ui.locator('.qi', { hasText: n });

  // While it works: its only window is minimized, and it is the extension's own.
  await waitHttp(`http://127.0.0.1:${CDP}/json/version`, 30000); // Chrome is up a moment after its program starts
  const cdp = await chromium.connectOverCDP(`http://127.0.0.1:${CDP}`);
  // Connecting the test robot takes over Chrome's downloads; give Chrome its normal behaviour back.
  await (await cdp.newBrowserCDPSession()).send('Browser.setDownloadBehavior', { behavior: 'default' });
  const bctx = cdp.contexts()[0];
  let [sw] = bctx.serviceWorkers();
  if (!sw) sw = await bctx.waitForEvent('serviceworker');
  await expect.poll(() => sw.evaluate(() => chrome.windows.getAll({ populate: true })
    .then((ws) => ws.map((w) => w.state + ':' + w.tabs.some((t) => (t.url || t.pendingUrl || '').endsWith('/working.html'))))), { timeout: 60000 })
    .toEqual(['minimized:true']);

  for (const n of names) await expect(row(n).locator('.qs.done')).toBeVisible({ timeout: 120000 });
  for (const n of names) {
    expect(await sha(path.join(folder, n)), n).toBe(await (await fetch(`${SITE}/hostsha/${n}`)).text());
  }
  // Every host tab closed again; still never a window you would see.
  await expect.poll(async () => (await sw.evaluate(() => chrome.tabs.query({}))).map((t) => t.url).filter((u) => /\/host\/|\/ad/.test(u)), { timeout: 15000 }).toEqual([]);
  // (and our "working" tab was not taken for an ad and closed).
  await sleep(4000);
  expect(await sw.evaluate(() => chrome.windows.getAll({ populate: true })
    .then((ws) => ws.map((w) => w.state + ':' + w.tabs.some((t) => t.url.endsWith('/working.html')))))).toEqual(['minimized:true']);
  await ui.screenshot({ path: path.join(OUT, 'auto-2-parts-done.png') });
  await cdp.close().catch(() => {});
});
