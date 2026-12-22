// Chrome extension tests. They load the real extension (extension/) into a
// real Chromium, start the real SwiftGet engine with its extension door
// (build/uiharness.exe -catch) and the fake website, then click download
// links on a web page like a person would.
//
// The extension is told (through its storage) to use the test port, so a
// real SwiftGet running on this PC is never touched.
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
const EXT_ID = 'fcjiocjnfcpjningeabidaiokhbeilch'; // fixed by the key in manifest.json
const PORT = Number(process.env.SWIFTGET_PORT_SITE); // chosen in playwright.config
const UI = Number(process.env.SWIFTGET_PORT_EXT_UI);
const CATCH = Number(process.env.SWIFTGET_PORT_CATCH);
const SITE = `http://127.0.0.1:${PORT}`;

let site, work, app, ctx, sw, ui, web;

// Other download managers on this PC (IDM) grab downloads from any program
// named chrome.exe, so the test browser runs under another name: a second
// name for the same file (a "hard link", no copy, no extra space).
function testBrowser() {
  const exe = chromium.executablePath(); // ...\chromium-NNNN\chrome-win64\chrome.exe
  const alias = path.join(path.dirname(exe), 'sgtest-browser.exe');
  if (!fs.existsSync(alias)) fs.linkSync(exe, alias);
  return alias;
}
const pageErrors = [];
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

async function waitHttp(url, ms = 15000) {
  const end = Date.now() + ms;
  while (Date.now() < end) {
    try { const r = await fetch(url); if (r.ok) return; } catch { /* not up yet */ }
    await sleep(100);
  }
  throw new Error('not reachable: ' + url);
}

async function startApp() {
  const proc = spawn(HARNESS, ['-port', String(UI), '-catch', String(CATCH), '-filehosts', 'localhost', '-data', path.join(work, 'data'),
    '-front', path.join(ROOT, 'frontend', 'dist')], { stdio: 'ignore' });
  const exited = new Promise((r) => proc.once('exit', r));
  await waitHttp(`http://127.0.0.1:${UI}/style.css`);
  return { proc, exited };
}

async function stopApp() {
  try { await fetch(`http://127.0.0.1:${UI}/quit`, { method: 'POST' }); } catch { /* gone */ }
  const res = await Promise.race([app.exited.then(() => 'closed'), sleep(20000).then(() => 'timeout')]);
  if (res === 'timeout') app.proc.kill();
  app = null;
}

async function sha(file) {
  const h = crypto.createHash('sha256');
  await new Promise((res, rej) => fs.createReadStream(file).on('data', (d) => h.update(d)).on('end', res).on('error', rej));
  return h.digest('hex');
}
async function siteSha(size) { return (await fetch(`${SITE}/sha/${size}`)).text(); }

function row(name) { return ui.locator('.qi', { hasText: name }); }

// What Chrome itself has in its own download list for a link.
async function chromeDownloads(part) {
  return sw.evaluate(async (p) => (await chrome.downloads.search({}))
    .filter((d) => (d.finalUrl || d.url).includes(p))
    .map((d) => ({ state: d.state, error: d.error || '' })), part);
}

async function popup() {
  const p = await ctx.newPage();
  await p.goto(`chrome-extension://${EXT_ID}/popup.html`);
  return p;
}

test.describe.configure({ mode: 'serial' });

test.beforeAll(async () => {
  for (const f of [HARNESS, SITE_EXE]) if (!fs.existsSync(f)) throw new Error('Build first: missing ' + f);
  work = path.join(OUT, 'ext-' + Date.now());
  fs.mkdirSync(path.join(work, 'data'), { recursive: true });
  EXT = testExtension(work, CATCH);
  fs.writeFileSync(path.join(work, 'data', 'settings.json'), JSON.stringify({
    downloadDir: path.join(work, 'dl'), connections: 8, maxActive: 3, scanFiles: false, askWhere: false, welcomed: true,
  }));
  site = spawn(SITE_EXE, ['-port', String(PORT)], { stdio: 'ignore' });
  await waitHttp(`${SITE}/sha/1`);
  app = await startApp();

  // Chrome's own downloads (when SwiftGet is off) go into the test folder on D:.
  const prof = path.join(work, 'chrome-profile');
  fs.mkdirSync(path.join(prof, 'Default'), { recursive: true });
  fs.writeFileSync(path.join(prof, 'Default', 'Preferences'), JSON.stringify({
    download: { default_directory: path.join(work, 'chrome-dl'), prompt_for_download: false },
  }));
  ctx = await chromium.launchPersistentContext(prof, {
    executablePath: testBrowser(),
    args: [`--disable-extensions-except=${EXT}`, `--load-extension=${EXT}`],
    viewport: { width: 1180, height: 760 },
  });
  [sw] = ctx.serviceWorkers();
  if (!sw) sw = await ctx.waitForEvent('serviceworker');
  await sw.evaluate((port) => chrome.storage.local.set({ ports: [port], testShadow: true }), CATCH);

  ui = await ctx.newPage();
  // The test robot normally takes over every download itself, which skips
  // the moment extensions see them. Give Chrome its normal behaviour back.
  await (await ctx.newCDPSession(ui)).send('Browser.setDownloadBehavior', { behavior: 'default' });
  ui.on('pageerror', (e) => pageErrors.push(String(e)));
  await ui.addInitScript(() => localStorage.setItem('groupsOpenAll', '1')); // see every file of a group
  await ui.goto(`http://127.0.0.1:${UI}/`);
  await ui.waitForSelector('#btnAdd');
  web = await ctx.newPage();
  await web.goto(`${SITE}/page`);
});

test.afterAll(async () => {
  if (ctx) await ctx.close().catch(() => {});
  if (app) await stopApp().catch(() => {});
  if (site) site.kill();
});

test('the extension loads with its fixed ID', async () => {
  expect(sw.url()).toBe(`chrome-extension://${EXT_ID}/background.js`);
});

test('the popup: connected, two switches, "Open SwiftGet" brings the window forward', async () => {
  const p = await popup();
  await expect(p.locator('#stTitle')).toHaveText('Connected');
  await expect(p.locator('#enabled')).toBeChecked();
  await expect(p.locator('#note')).toBeHidden();
  await expect(p.locator('#count')).toHaveText(/^\d+ sent to SwiftGet$/);
  await expect(p.locator('#open')).toBeVisible(); // saving a page and game parts are on the right-click menu
  await expect(p.locator('button', { hasText: /game parts|Save this page/ })).toHaveCount(0);
  await p.setViewportSize({ width: 280, height: 170 });
  const spill = await p.evaluate(() => [...document.querySelectorAll('body *')].filter((e) => e.clientWidth > 0 && e.scrollWidth > e.clientWidth + 1).map((e) => e.id || e.tagName));
  expect(spill, 'text spilling out of its box').toEqual([]);
  await p.screenshot({ path: path.join(OUT, 'ext-1-popup.png') });
  await p.locator('#open').click();
  await expect.poll(async () => JSON.stringify(await (await fetch(`http://127.0.0.1:${UI}/opened`)).json())).toContain('(shown)');
  await p.close().catch(() => {}); // it closes itself
});

test('clicking a download link sends it to SwiftGet, not Chrome', async () => {
  const size = 20 * 1024 * 1024;
  await web.bringToFront();
  await web.click('#big');
  const r = row('caught.bin');
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 90000 });
  expect(await sha(path.join(work, 'dl', 'Other', 'caught.bin'))).toBe(await siteSha(size));
  // The window jumped to it and said where it came from.
  await expect(r).toHaveClass(/sel/);
  await expect(ui.locator('#toast')).toContainText('From Chrome: caught.bin');
  // Chrome's own copy was cancelled and taken off its list.
  await expect.poll(() => chromeDownloads('caught.bin')).toEqual([]);
  await ui.bringToFront();
  await ui.screenshot({ path: path.join(OUT, 'ext-2-caught.png') });
});

test('Settings says the extension can reach SwiftGet, and how to add it', async () => {
  await ui.bringToFront();
  await ui.click('#btnSettings');
  await ui.click('#sp-chrome');
  await expect(ui.locator('#extLive')).toContainText('Connected. SwiftGet is in Chrome', { timeout: 40000 });
  await expect(ui.locator('.cslist')).toBeHidden(); // nothing left to do
  await ui.screenshot({ path: path.join(OUT, 'ext-4-settings.png') });
  await ui.keyboard.press('Escape');
  await expect(ui.locator('#veil')).toBeHidden();
});

test('a file that needs a login works, because the login cookie and page are passed on', async () => {
  const size = 6291456;
  await web.goto(`${SITE}/login`); // sets the cookie and comes back to the page
  await expect(web).toHaveURL(`${SITE}/page`);
  await web.click('#private');
  const r = row('members-only.zip');
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(await sha(path.join(work, 'dl', 'Compressed', 'members-only.zip'))).toBe(await siteSha(size));
  // The cookie is not kept on disk once the file is done.
  await sleep(1500);
  expect(fs.readFileSync(path.join(work, 'data', 'downloads.json'), 'utf8')).not.toContain('letmein');
});

test('the name a page gives a link (<a download>) is kept', async () => {
  await web.click('#named');
  const r = row('Quarterly report.pdf');
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(await sha(path.join(work, 'dl', 'Documents', 'Quarterly report.pdf'))).toBe(await siteSha(1048576));
});

test('right-click "Download with SwiftGet" sends the link', async () => {
  const menus = await sw.evaluate(() => new Promise((r) => chrome.contextMenus.update('swiftget-link', {}, () => r(!chrome.runtime.lastError))));
  expect(menus).toBe(true); // the menu item exists
  const took = await sw.evaluate((u) => self.swiftget.menuDownload({ linkUrl: u, pageUrl: u }, null), `${SITE}/file/3145728/second.bin`);
  expect(took).toBe(true);
  await expect(row('second.bin').locator('.qs.done')).toBeVisible({ timeout: 60000 });
});

test('a web page cannot send downloads to SwiftGet by itself', async () => {
  const before = await ui.locator('.qi').count();
  const result = await web.evaluate(async (port) => {
    const out = [];
    for (const p of ['/add', '/hello', '/grab']) {
      try {
        const r = await fetch(`http://127.0.0.1:${port}${p}`, {
          method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ url: `http://127.0.0.1:${PORT}/file/1024/evil.bin` }),
        });
        out.push(r.status);
      } catch { out.push('blocked'); }
    }
    return out;
  }, CATCH);
  for (const x of result) expect(x === 'blocked' || x === 403).toBe(true);
  await sleep(1000);
  await expect(ui.locator('.qi')).toHaveCount(before);
  await expect(row('evil.bin')).toHaveCount(0);
});

test('with "Ask where to save" on, a download from Chrome opens the Save box first', async () => {
  await ui.evaluate(async () => {
    const s = await window.go.bridge.App.GetSettings();
    await window.go.bridge.App.SaveSettings({ ...s, askWhere: true });
  });
  await web.bringToFront();
  await web.click('#ask');
  await ui.bringToFront();
  await expect(ui.locator('#svName')).toHaveValue('holiday.mp4', { timeout: 15000 });
  await expect(ui.locator('#svMeta')).toContainText('2.0 MB · Videos · from 127.0.0.1');
  await expect(ui.locator('#toast')).toContainText('From Chrome: holiday.mp4');
  await expect.poll(() => chromeDownloads('holiday.mp4')).toEqual([]); // Chrome let go of it
  const dir = path.join(work, 'Films');
  await ui.fill('#svDir', dir);
  await ui.screenshot({ path: path.join(OUT, 'ext-5-save-box.png') });
  await ui.click('#svStart');
  await expect(row('holiday.mp4').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(await sha(path.join(dir, 'holiday.mp4'))).toBe(await siteSha(2097152));
  await ui.evaluate(async () => {
    const s = await window.go.bridge.App.GetSettings();
    await window.go.bridge.App.SaveSettings({ ...s, askWhere: false });
  });
});

test('"Save this page" sends the page as Chrome shows it (built by scripts) to the Grab box', async () => {
  await web.goto(`${SITE}/js-page`);
  await expect(web.locator('body')).toContainText('Built by JavaScript');
  // What the right-click menu does ("Save this page with SwiftGet"), with the
  // web page as the tab in front, like a person does.
  await web.bringToFront();
  const r = await sw.evaluate(async () => { const [tab] = await chrome.tabs.query({ active: true, lastFocusedWindow: true }); return self.swiftget.grabTab(tab, ''); });
  expect(r.ok, JSON.stringify(r)).toBe(true);
  await ui.bringToFront();
  await expect(ui.locator('#gveil')).toBeVisible({ timeout: 15000 });
  await expect(ui.locator('#gSub')).toContainText('as Chrome shows it');
  await expect(ui.locator('#gDoc')).toContainText('Built by JavaScript');
  await expect(ui.locator('#gNote')).toBeHidden(); // the full page arrived, so no warning
  await ui.locator('#gTabs button', { hasText: 'Documents' }).click();
  await expect(ui.locator('.grow', { hasText: 'js-made.pdf' }).locator('input')).toBeChecked();
  await ui.screenshot({ path: path.join(OUT, 'ext-6-grab.png') });
  const folder = path.join(work, 'Grabbed JS');
  await ui.fill('#gFolder', folder);
  await ui.click('#gSave');
  await expect(ui.locator('#gResult')).toContainText('Saved', { timeout: 60000 });
  await ui.click('#gDone');
  await expect(row('js-made.pdf').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(await sha(path.join(folder, 'Documents', 'js-made.pdf'))).toBe(await siteSha(4096));
  expect(fs.readFileSync(path.join(folder, 'Sources.csv'), 'utf8')).toContain(`${SITE}/js-page`);
  await web.goto(`${SITE}/page`);
});

// The right-click menu has "Download all game parts": the window opens on the parts only.
test('"Download all game parts" in Chrome opens the list of parts in SwiftGet', async () => {
  await web.goto(`${SITE}/paste/#secret-key`);
  await expect(web.locator('a[href*="/host/"]').first()).toBeVisible();
  await web.bringToFront();
  const r = await sw.evaluate(async () => { const [tab] = await chrome.tabs.query({ active: true, lastFocusedWindow: true }); return self.swiftget.grabTab(tab, 'parts'); });
  expect(r.ok, JSON.stringify(r)).toBe(true);
  await ui.bringToFront();
  await expect(ui.locator('#gParts')).toBeVisible({ timeout: 15000 });
  await expect(ui.locator('#gTabs')).toBeHidden();
  await ui.keyboard.press('Escape');
  await expect(ui.locator('#gveil')).toBeHidden();
  await web.goto(`${SITE}/page`);
});

// A game in parts on a file host (like a FitGirl paste with DataNodes links):
// the paste is read (it only shows its links after its script ran), the parts
// are grouped, and "Download" goes through every part's page in this Chrome
// by itself: countdowns, Continue, Download. One page asks "are you a
// person?": SwiftGet says so, the person ticks the box, and it carries on.
test('Refresh link: open the page again in Chrome, click the download, and the old download carries on with the fresh link', async () => {
  await web.bringToFront();
  await web.goto(`${SITE}/page`);
  await web.click('#refreshSlow');
  const r = row('refresh.bin');
  await expect(r).toBeVisible({ timeout: 15000 });
  await ui.bringToFront();
  await r.click();
  await expect(ui.locator('#dMap i.c1').first()).toBeVisible({ timeout: 15000 }); // it is downloading
  await ui.click('#btnRefresh');
  await expect(ui.locator('#dlgTitle')).toHaveText('Refresh link');
  await expect(ui.locator('#rfLink')).toHaveValue(''); // not the old link, which looked like a fresh one
  await ui.locator('#dlgBtns button', { hasText: 'Use this link' }).click();
  await expect(ui.locator('#dlg')).toContainText('Paste a fresh link first');
  await ui.click('#rfPage');
  await expect(ui.locator('#rfWait')).toContainText('Waiting for you to click');
  const opened = await (await fetch(`http://127.0.0.1:${UI}/opened`)).json();
  expect(opened).toContain(`(chrome) ${SITE}/page`);
  await ui.screenshot({ path: path.join(OUT, 'ext-5-refresh-wait.png') });
  // The person clicks the download on the page again.
  await web.bringToFront();
  await web.click('#refreshFresh'); // this site needs 2.5 s to answer; Chrome waits only 1.5 s for SwiftGet
  await ui.bringToFront();
  await expect(ui.locator('#veil')).toBeHidden({ timeout: 30000 });
  await expect(ui.locator('#toast')).toContainText('Got a fresh link');
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 90000 });
  await expect(row('refresh.bin')).toHaveCount(1); // no second download
  expect(await sha(path.join(work, 'dl', 'Other', 'refresh.bin'))).toBe(await siteSha(12582912));
  const list = JSON.parse(fs.readFileSync(path.join(work, 'data', 'downloads.json'), 'utf8')).downloads;
  expect(list.find((d) => d.fileName === 'refresh.bin').url).toContain('fresh=1');
  expect((await chromeDownloads('refresh.bin')).length).toBe(0); // Chrome kept no copy
});

test('Game parts: all parts of a game download without clicking each page', async () => {
  await ui.bringToFront();
  await ui.click('#btnMore'); await ui.click('#btnParts');
  await ui.fill('#grabLink', `${SITE}/paste/?check=1#secret-key`);
  await ui.locator('#grabLink').press('Enter');
  await expect(ui.locator('#gveil')).toBeVisible({ timeout: 60000 });
  await expect(ui.locator('#gParts')).toBeVisible();
  const set = ui.locator('.gset').first();
  await expect(set.locator('.gname').first()).toHaveText('Tea Quest');
  await expect(set).toContainText('4 parts + 3 extras on localhost');
  await expect(set.locator('.grow')).toHaveCount(7);
  // The whole part name shows (it was once cut to "Tea_Que…").
  const nameBox = set.locator('.grow .gname').first();
  expect(await nameBox.evaluate((e) => e.scrollWidth <= e.clientWidth + 1)).toBe(true);
  await set.locator('#gPartsEnglish').click();
  await expect(set.locator('.grow', { hasText: 'fg-selective-french.bin' }).locator('input')).not.toBeChecked();
  await expect(set.locator('.grow', { hasText: 'fg-selective-english.bin' }).locator('input')).toBeChecked();
  await expect(ui.locator('#gPartsGo0')).toHaveText('Download 6 parts');
  const folder = path.join(work, 'Tea Quest');
  await ui.fill('#gSetFolder0', folder);
  await ui.screenshot({ path: path.join(OUT, 'ext-7-game-parts.png') });

  await sw.evaluate(() => self.swiftget.connectLive());
  await ui.click('#gPartsGo0');
  await expect(ui.locator('#gPartsResult')).toContainText('6 parts of Tea Quest added');
  await ui.click('#gDone');

  // Part 2's page asks for the person check: the tab comes forward, SwiftGet says so.
  let checkPage = null;
  await expect.poll(async () => {
    checkPage = ctx.pages().find((p) => p.url().includes('/host/c02/') && p.url().includes('step=2')) || null;
    return checkPage ? await checkPage.locator('#check').isVisible().catch(() => false) : false;
  }, { timeout: 60000 }).toBe(true);
  await expect(ui.locator('#partsBar')).toContainText('Chrome needs you', { timeout: 15000 });
  await ui.screenshot({ path: path.join(OUT, 'ext-8-needs-you.png') });
  await checkPage.check('#human');

  const names = ['Tea_Quest_--_fitgirl-repacks.site_--_.part1.rar', 'Tea_Quest_--_fitgirl-repacks.site_--_.part2.rar',
    'Tea_Quest_--_fitgirl-repacks.site_--_.part3.rar', 'Tea_Quest_--_fitgirl-repacks.site_--_.part4.rar',
    'fg-selective-english.bin', 'fg-optional-bonus.bin'];
  for (const n of names) await expect(row(n).locator('.qs.done')).toBeVisible({ timeout: 90000 });
  await expect(ui.locator('#setDone')).toContainText('All 6 parts of Tea Quest are downloaded', { timeout: 10000 });
  await expect(ui.locator('#setDoneOpen')).toBeVisible();
  await ui.screenshot({ path: path.join(OUT, 'ext-9-parts-done.png') });
  for (const n of names) {
    expect(await sha(path.join(folder, n)), n).toBe(await (await fetch(`${SITE}/hostsha/${n}`)).text());
  }
  expect(fs.existsSync(path.join(folder, 'fg-selective-french.bin'))).toBe(false);
  // Never pressed "Premium" or the app link; every host tab (and pop-up) closed;
  // Chrome kept no copy of its own.
  const visits = await (await fetch(`${SITE}/site-visits`)).json();
  expect(visits['/premium'] || 0).toBe(0);
  expect(visits['/app'] || 0).toBe(0);
  expect(visits['/ad'] || 0).toBeGreaterThan(0); // the ads did open (and were closed below)
  // Part 4 is on a page like FuckingFast's: a DOWNLOAD button with no link address,
  // the first click opens ads, the second asks the site for the file (7 Dec: it was never pressed).
  expect(visits['/hostgo/f04'] || 0).toBeGreaterThan(0);
  const hostTabs = async () => (await sw.evaluate(() => chrome.tabs.query({}))).map((t) => t.url || t.pendingUrl || '').filter((u) => /\/host\/|\/ad/.test(u));
  await expect.poll(hostTabs, { timeout: 10000 }).toEqual([]);
  await sleep(4000); // a pop-up that loads late must be gone too (ads opened "noopener" were once left open)
  expect(await hostTabs()).toEqual([]);
  expect((await chromeDownloads('/hostfile/')).length).toBe(0);
  await expect(ui.locator('#partsBar')).toBeHidden();
  await ui.locator('#setDone button', { hasText: 'OK' }).click();
  await expect(ui.locator('#setDone')).toBeHidden();
});

// User request (7 Dec): "adapt to sites". A host whose button no rule knows: the
// extension asks once, the person clicks it once, and the other parts of that
// site go by themselves (the button is remembered for the site).
test('Game parts: a button SwiftGet does not know is shown once, then remembered for the site', async () => {
  await sw.evaluate(() => chrome.storage.local.set({ testAskAfter: 3000 }));
  await sw.evaluate(() => chrome.storage.local.remove('learned'));
  await ui.bringToFront();
  await ui.click('#btnMore'); await ui.click('#btnParts');
  await ui.fill('#grabLink', `${SITE}/paste/?teach=1#secret-key`);
  await ui.locator('#grabLink').press('Enter');
  await expect(ui.locator('#gveil')).toBeVisible({ timeout: 60000 });
  const set = ui.locator('.gset').first();
  await expect(set.locator('.grow')).toHaveCount(7);
  await set.locator('#gPartsEnglish').click();
  const folder = path.join(work, 'Tea Quest taught');
  await ui.fill('#gSetFolder0', folder);
  await sw.evaluate(() => self.swiftget.connectLive());
  await ui.click('#gPartsGo0');
  await expect(ui.locator('#gPartsResult')).toContainText('6 parts of Tea Quest added');
  await ui.click('#gDone');
  // It cannot find the button: it asks.
  await expect(ui.locator('#partsBar')).toContainText('Chrome needs you', { timeout: 60000 });
  let odd = null;
  await expect.poll(async () => {
    odd = ctx.pages().find((p) => p.url().includes('/host/u')) || null;
    return odd ? await odd.locator('.get-file-box').isVisible().catch(() => false) : false;
  }, { timeout: 30000 }).toBe(true);
  await ui.screenshot({ path: path.join(OUT, 'ext-10-show-the-button.png') });
  await odd.click('.get-file-box'); // the one and only click by the person
  const names = ['Tea_Quest_--_fitgirl-repacks.site_--_.part1.rar', 'Tea_Quest_--_fitgirl-repacks.site_--_.part2.rar',
    'Tea_Quest_--_fitgirl-repacks.site_--_.part3.rar', 'Tea_Quest_--_fitgirl-repacks.site_--_.part4.rar',
    'fg-selective-english.bin', 'fg-optional-bonus.bin'];
  for (const n of names) {
    await expect.poll(() => fs.existsSync(path.join(folder, n)), { timeout: 120000, message: n }).toBe(true);
  }
  for (const n of names) {
    await expect.poll(async () => sha(path.join(folder, n)).catch(() => ''), { timeout: 30000, message: n })
      .toBe(await (await fetch(`${SITE}/hostsha/${n}`)).text());
  }
  const learned = await sw.evaluate(() => chrome.storage.local.get('learned').then((s) => s.learned || {}));
  expect(JSON.stringify(learned.localhost || [])).toContain('grab the file');
  expect((learned.localhost || []).length).toBe(1); // remembered once, not once per part
  await expect(ui.locator('#partsBar')).toBeHidden({ timeout: 15000 });
  if (await ui.locator('#setDone').isVisible()) await ui.locator('#setDone button', { hasText: 'OK' }).click();
  await sw.evaluate(() => chrome.storage.local.remove(['testAskAfter', 'learned']));
});

// ---------- The Download button on videos ----------
const FFMPEG = process.env.SWIFTGET_FFMPEG || 'D:\\Tools\\ffmpeg\\bin\\ffmpeg.exe';
function streamsOf(file) {
  const r = spawnSync(FFMPEG, ['-hide_banner', '-i', file], { encoding: 'utf8' });
  return [...r.stderr.matchAll(/Stream #\d+:\d+[^:]*: (Video|Audio)/g)].map((m) => m[1]).join('+');
}
const vbtn = (p) => p.locator('swiftget-video-button .b');
const vmenu = (p) => p.locator('swiftget-video-button .m');
async function hoverVideo(p, sel = 'video') {
  const r = await p.locator(sel).boundingBox();
  await p.mouse.move(r.x + 40, r.y + r.height - 40);
  await p.mouse.move(r.x + r.width / 2, r.y + r.height / 2, { steps: 4 });
  return r;
}
// Where SwiftGet saved a file (an earlier test may have chosen a folder for videos).
async function savedAs(name) {
  let found = '';
  await expect.poll(() => {
    try {
      const list = JSON.parse(fs.readFileSync(path.join(work, 'data', 'downloads.json'), 'utf8')).downloads || [];
      found = (list.find((d) => d.fileName === name && d.savedAs) || {}).savedAs || '';
    } catch { found = ''; }
    return found;
  }, { timeout: 10000 }).not.toBe('');
  return found;
}
async function videoHits() { return (await fetch(`${SITE}/video-hits`)).json(); }

test('Video button: shows only over a video (not in fullscreen), sends nothing until clicked', async () => {
  await web.bringToFront();
  await web.goto(`${SITE}/video/watch/plain.html`);
  const before = await videoHits();
  await web.mouse.move(5, 5);
  await expect(vbtn(web)).toHaveCount(0); // nothing on the page until the mouse is over a video
  const r = await hoverVideo(web);
  await expect(vbtn(web)).toBeVisible();
  const b = await vbtn(web).boundingBox();
  // Top right corner of the video.
  expect(b.x + b.width).toBeGreaterThan(r.x + r.width - 40);
  expect(b.x + b.width).toBeLessThanOrEqual(r.x + r.width);
  expect(b.y).toBeLessThan(r.y + 40);
  await web.screenshot({ path: path.join(OUT, 'ext-10-video-button.png') });
  // Moving away hides it.
  await web.mouse.move(r.x + r.width + 200, r.y + r.height + 60, { steps: 3 });
  await expect(vbtn(web)).toBeHidden();
  // Fullscreen: no button.
  await web.click('#fs');
  await expect.poll(() => web.evaluate(() => !!document.fullscreenElement)).toBe(true);
  await web.mouse.move(300, 300, { steps: 3 });
  await web.mouse.move(400, 350, { steps: 3 });
  await sleep(300);
  expect(await vbtn(web).isVisible().catch(() => false)).toBe(false);
  await web.evaluate(() => document.exitFullscreen());
  await expect.poll(() => web.evaluate(() => !!document.fullscreenElement)).toBe(false);
  // Nothing was asked or downloaded by just looking.
  expect(await videoHits()).toEqual(before);
  await expect(ui.locator('.qi', { hasText: 'Garden walk' })).toHaveCount(0);
  // A page's own script cannot press the button.
  await web.evaluate(() => document.querySelector('swiftget-video-button').shadowRoot.querySelector('.b').click());
  await sleep(300);
  await expect(vmenu(web)).toBeHidden();
});

test('Video button: on YouTube only on a video page, not on the previews in lists', async () => {
  // A stand-in for youtube.com (nothing goes to the internet).
  const fake = '<title>YouTube</title><body style="margin:0"><video width="640" height="360" style="background:#000"></video></body>';
  await web.route('https://www.youtube.com/**', (r) => r.fulfill({ contentType: 'text/html', body: fake }));
  await web.goto('https://www.youtube.com/');
  await hoverVideo(web);
  await sleep(400);
  await expect(vbtn(web)).toHaveCount(0);
  await web.goto('https://www.youtube.com/watch?v=abc123');
  await hoverVideo(web);
  await expect(vbtn(web)).toBeVisible();
  await web.unroute('https://www.youtube.com/**');
  await web.goto(`${SITE}/video/watch/plain.html`);
});

test('Video button: × hides it on that video (so it never covers the close button of a pop-up)', async () => {
  await web.goto(`${SITE}/video/watch/plain.html`);
  const r = await hoverVideo(web);
  const x = web.locator('swiftget-video-button .x');
  await expect(x).toBeVisible();
  const b = await vbtn(web).boundingBox(), xb = await x.boundingBox();
  expect(xb.x).toBeGreaterThan(b.x + b.width - 1); // right of the button,
  expect(xb.x + xb.width).toBeLessThanOrEqual(r.x + r.width); // still on the video
  await web.screenshot({ path: path.join(OUT, 'ext-12-video-button-close.png') });
  // A page's own script cannot press it.
  await web.evaluate(() => document.querySelector('swiftget-video-button').shadowRoot.querySelector('.x').click());
  await expect(vbtn(web)).toBeVisible();
  await x.click();
  await expect(vbtn(web)).toBeHidden();
  await expect(x).toBeHidden();
  await hoverVideo(web);
  await sleep(400);
  await expect(vbtn(web)).toBeHidden();
  // Opening the page again brings it back.
  await web.reload();
  await hoverVideo(web);
  await expect(vbtn(web)).toBeVisible();
});

test('Video button: click, choose a quality, and SwiftGet downloads it', async () => {
  await hoverVideo(web);
  await vbtn(web).click();
  await expect(vmenu(web)).toBeVisible();
  await expect(vmenu(web).locator('.t')).toHaveText('Garden walk', { timeout: 60000 });
  await expect(vmenu(web).locator('.q').first()).toBeFocused();
  await web.screenshot({ path: path.join(OUT, 'ext-11-video-menu.png') });
  await vmenu(web).locator('.q').first().click();
  await expect(vmenu(web)).toContainText('Downloading in SwiftGet');
  await expect(vmenu(web)).toBeHidden({ timeout: 6000 });
  await expect(row('Garden walk.mp4').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(streamsOf(await savedAs('Garden walk.mp4'))).toBe('Video+Audio');
});

test('Video button: a player that builds its video by script is found through what the tab played', async () => {
  await web.goto(`${SITE}/video/watch/player.html`);
  await expect.poll(() => web.evaluate(() => window.played || 0)).toBeGreaterThan(0);
  await hoverVideo(web, '#v'); // a cover lies over the video, like on YouTube
  await vbtn(web).click();
  await expect(vmenu(web).locator('.t')).toHaveText('Tea ceremony', { timeout: 90000 });
  await vmenu(web).locator('.q').first().click();
  await expect(row('Tea ceremony.mp4').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(streamsOf(await savedAs('Tea ceremony.mp4'))).toBe('Video+Audio');
});

test('Video button: a video only for signed-in people downloads with Chrome\'s sign-in; More choices opens the box', async () => {
  await ctx.addCookies([{ name: 'member', value: 'yes', url: SITE, expires: Math.floor(Date.now() / 1000) + 3600 }]);
  await web.goto(`${SITE}/video/members/watch.html`);
  await hoverVideo(web);
  await vbtn(web).click();
  await expect(vmenu(web).locator('.t')).toHaveText('Members film', { timeout: 60000 });
  await vmenu(web).locator('.more').click();
  await expect(vmenu(web)).toContainText('Opened in the SwiftGet window');
  await ui.bringToFront();
  await expect(ui.locator('#vTitle')).toHaveText('Members film', { timeout: 30000 });
  await ui.screenshot({ path: path.join(OUT, 'ext-12-video-more.png') });
  await ui.click('#vGo');
  await expect(ui.locator('#veil')).toBeHidden();
  await expect(row('Members film.mp4').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(streamsOf(await savedAs('Members film.mp4'))).toBe('Video+Audio');
  expect((await videoHits())['members/film.mp4']).toBeGreaterThan(0);
  await ctx.clearCookies();
  await web.bringToFront();
});

test('Video button: SwiftGet says so when there is no video to download; the popup can hide the button', async () => {
  await web.goto(`${SITE}/video/watch/empty.html`); // an empty video; yt-dlp finds nothing and nothing played
  await hoverVideo(web);
  await vbtn(web).click();
  await expect(vmenu(web).locator('.e')).toContainText('no video', { timeout: 60000 });
  await web.keyboard.press('Escape');
  await expect(vmenu(web)).toBeHidden();

  const p = await popup();
  await p.locator('#videoButton').click();
  await expect(p.locator('#videoButton')).not.toBeChecked();
  await p.close();
  await web.goto(`${SITE}/video/watch/plain.html`);
  await hoverVideo(web);
  await sleep(400);
  await expect(vbtn(web)).toHaveCount(0);
  await sw.evaluate(() => chrome.storage.local.set({ videoButton: true }));
  await web.goto(`${SITE}/page`); // back where the next tests expect it
});

test('Torrents: clicking a magnet link or a .torrent link opens the SwiftGet torrent box, not Chrome', async () => {
  await web.goto(`${SITE}/torrent/page.html`);
  await web.click('#magnet');
  await expect(ui.locator('#tName')).toHaveText('Tea Quest', { timeout: 60000 });
  await expect(ui.locator('#tEnglish')).toBeVisible();
  await ui.keyboard.press('Escape');
  await expect(ui.locator('#veil')).toBeHidden();
  await web.click('#tfile');
  await expect(ui.locator('#tName')).toHaveText('Tea Quest', { timeout: 30000 });
  await expect.poll(() => chromeDownloads('Tea-Quest.torrent'), { timeout: 10000 }).toEqual([]);
  await ui.screenshot({ path: path.join(OUT, 'ext-torrent-box.png') });
  await ui.keyboard.press('Escape');
  await web.goto(`${SITE}/page`);
});

// YouTube's "confirm you are not a robot": a pasted YouTube link is tried once
// more with the browser's YouTube sign-in (asked over the live line).
test('YouTube robot check: a pasted link gets past it with the browser\'s YouTube sign-in', async () => {
  const link = 'https://www.youtube.com/watch?v=robotcheck1';
  const paste = async () => {
    await ui.bringToFront();
    await ui.click('#btnAdd');
    await ui.locator('#dlgBody textarea').fill(link);
    await ui.locator('#dlgBody textarea').press('Enter');
  };
  // Not signed in to YouTube: the robot message stays, with what to do.
  await paste();
  await expect(ui.locator('#dlgErr')).toContainText('Sign in to YouTube in your browser', { timeout: 30000 });
  await ui.keyboard.press('Escape');
  await expect(ui.locator('#veil')).toBeHidden();
  // Signed in (a YouTube cookie in this browser, and one of another site that must not be sent).
  await sw.evaluate(async () => {
    await chrome.cookies.set({ url: 'https://www.youtube.com/', domain: '.youtube.com', name: 'SID', value: 'test-sid', secure: true, expirationDate: Date.now() / 1000 + 3600 });
    await chrome.cookies.set({ url: 'https://accounts.example.com/', name: 'BANK', value: 'not-for-youtube', secure: true, expirationDate: Date.now() / 1000 + 3600 });
  });
  await paste();
  await expect(ui.locator('#vTitle')).toHaveText('Signed in past the robot check', { timeout: 30000 });
  await ui.screenshot({ path: path.join(OUT, 'ext-10-robot-check.png') });
  await ui.keyboard.press('Escape');
  await sw.evaluate(async () => {
    await chrome.cookies.remove({ url: 'https://www.youtube.com/', name: 'SID' });
    await chrome.cookies.remove({ url: 'https://accounts.example.com/', name: 'BANK' });
  });
});

// "On this page": what can be downloaded on the page in front, only the best 4
// (programs, packed files, music, videos first), one click each.
test('the popup lists what can be downloaded on the page (the best 4), and one click sends it to SwiftGet', async () => {
  await web.goto(`${SITE}/files-page`);
  const tabOf = (u) => sw.evaluate(async (u) => (await chrome.tabs.query({})).find((t) => t.url === u).id, u);
  const tabId = await tabOf(`${SITE}/files-page`);
  const p = await ctx.newPage();
  await p.goto(`chrome-extension://${EXT_ID}/popup.html?tab=${tabId}`);
  await expect(p.locator('#found .item')).toHaveCount(4);
  await expect(p.locator('#found .item .tx b')).toHaveText(['tea-setup.exe', 'tea-pack.zip', 'tea-song.mp3', 'tea-film.mp4']);
  await expect(p.locator('#found .item .tx span').first()).toHaveText('Program · 127.0.0.1');
  await expect(p.locator('#more')).toHaveText('and 2 more in SwiftGet ›'); // the PDF and the torrent; the second Setup link is the same file
  await p.setViewportSize({ width: 280, height: 400 });
  const spill = await p.evaluate(() => [...document.querySelectorAll('body *')].filter((e) => e.clientWidth > 0 && getComputedStyle(e).textOverflow !== 'ellipsis' && e.scrollWidth > e.clientWidth + 1).map((e) => e.id || e.className || e.tagName));
  expect(spill, 'text spilling out of its box').toEqual([]);
  await p.screenshot({ path: path.join(OUT, 'ext-11-on-this-page.png') });
  await p.locator('#found .item').first().locator('.get').click();
  await expect(p.locator('#found .item').first().locator('.get.done')).toBeVisible({ timeout: 15000 });
  await expect(row('tea-setup.exe')).toHaveCount(1, { timeout: 20000 });
  // The torrent goes to the torrent box, not the list.
  const tor = await sw.evaluate((t) => self.swiftget.foundOn({ id: t, url: 'https://example.com/x' }).then((r) => r.items.length), tabId);
  expect(tor).toBe(4);
  await p.close();

  // A video page: the video itself comes first and opens the video box.
  const v = await sw.evaluate((t) => self.swiftget.foundOn({ id: t, url: 'https://www.youtube.com/watch?v=abc', title: '(2) Tea ceremony - YouTube' }), tabId);
  expect(v.items[0]).toMatchObject({ kind: 'page-video', name: 'Tea ceremony' });
  expect(v.total).toBe(7);

  // A page with nothing: one quiet line.
  await web.goto(`${SITE}/gone`);
  const p2 = await ctx.newPage();
  await p2.goto(`chrome-extension://${EXT_ID}/popup.html?tab=${await tabOf(`${SITE}/gone`)}`);
  await expect(p2.locator('#found .empty')).toHaveText('Nothing to download on this page');
  await expect(p2.locator('#found .item')).toHaveCount(0);
  await p2.close();
  await web.goto(`${SITE}/page`);
});

test('switched off in the popup: Chrome downloads the file itself', async () => {
  const p = await popup();
  await expect(p.locator('#stTitle')).toHaveText('Connected');
  await p.locator('label.toggle', { hasText: 'Catch browser downloads' }).click();
  await expect(p.locator('#stTitle')).toHaveText('Switched off');
  await p.close();

  await web.bringToFront();
  await web.click('#plain');
  await expect.poll(() => chromeDownloads('chrome-kept.bin'), { timeout: 30000 }).toEqual([{ state: 'complete', error: '' }]);
  await expect(row('chrome-kept.bin')).toHaveCount(0);

  const p2 = await popup();
  await p2.locator('label.toggle', { hasText: 'Catch browser downloads' }).click();
  await expect(p2.locator('#stTitle')).toHaveText('Connected');
  await p2.close();
});

test('SwiftGet closed: Chrome downloads the file itself, nothing is lost', async () => {
  await stopApp();
  const p = await popup();
  await expect(p.locator('#stTitle')).toHaveText('Not running');
  await p.screenshot({ path: path.join(OUT, 'ext-3-not-running.png') });
  await p.close();

  await web.bringToFront();
  await web.click('#closed');
  await expect.poll(() => chromeDownloads('app-closed.bin'), { timeout: 30000 }).toEqual([{ state: 'complete', error: '' }]);

  // The right-click menu falls back to Chrome too.
  const took = await sw.evaluate((u) => self.swiftget.menuDownload({ linkUrl: u, pageUrl: u }, null), `${SITE}/file/4096/menu-fallback.bin`);
  expect(took).toBe(false);
  await expect.poll(() => chromeDownloads('menu-fallback.bin'), { timeout: 30000 }).toEqual([{ state: 'complete', error: '' }]);
});

test('SwiftGet started again: it is found by itself', async () => {
  app = await startApp();
  const p = await popup();
  await expect(p.locator('#stTitle')).toHaveText('Connected');
  await p.close();
  expect(pageErrors).toEqual([]);
});
