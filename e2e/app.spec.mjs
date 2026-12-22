// Window tests. They start the real SwiftGet engine with the real window code
// (build/uiharness.exe serves frontend/dist to a normal browser, because the
// Wails window cannot be driven by a test robot) and a fake website
// (build/testsite.exe), then click through the window like a person would.
// Each run uses its own empty folder, so your real downloads are never touched.
import { test, expect, chromium } from '@playwright/test';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import crypto from 'node:crypto';

const ROOT = path.resolve(import.meta.dirname, '..');
const HARNESS = path.join(ROOT, 'build', 'uiharness.exe');
const SITE_EXE = path.join(ROOT, 'build', 'testsite.exe');
const OUT = path.join(ROOT, 'test-output');
const PORT = Number(process.env.SWIFTGET_PORT_SITE); // chosen in playwright.config
const UI = Number(process.env.SWIFTGET_PORT_APP_UI);
const FTP = `127.0.0.1:${process.env.SWIFTGET_PORT_FTP}`;
const SITE = `http://127.0.0.1:${PORT}`;

let site;
let work;
let app;
let browser;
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

async function launch() {
  const proc = spawn(HARNESS, ['-port', String(UI), '-filehosts', 'localhost', '-videohosts', 'localhost', '-searchsite', SITE, '-telegram', SITE + '/tg', '-data', path.join(work, 'data'), '-front', path.join(ROOT, 'frontend', 'dist')], { stdio: 'ignore' });
  const exited = new Promise((r) => proc.once('exit', r));
  await waitHttp(`http://127.0.0.1:${UI}/style.css`);
  const page = await browser.newPage({ viewport: { width: 1180, height: 760 } });
  await page.addInitScript(() => { if (!sessionStorage.getItem('foldGroups')) localStorage.setItem('groupsOpenAll', '1'); });
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('console', (m) => { if (m.type() === 'error') pageErrors.push(m.text()); });
  await page.goto(`http://127.0.0.1:${UI}/`);
  await page.waitForSelector('#btnAdd');
  return { proc, exited, page };
}

// Close "the window" the normal way, so SwiftGet saves.
async function closeApp(a) {
  await a.page.close().catch(() => {});
  try { await fetch(`http://127.0.0.1:${UI}/quit`, { method: 'POST' }); } catch { /* already gone */ }
  const res = await Promise.race([a.exited.then(() => 'closed'), sleep(20000).then(() => 'timeout')]);
  if (res === 'timeout') { a.proc.kill(); throw new Error('SwiftGet did not close within 20 seconds'); }
}

async function sha(file) {
  const h = crypto.createHash('sha256');
  await new Promise((res, rej) => fs.createReadStream(file).on('data', (d) => h.update(d)).on('end', res).on('error', rej));
  return h.digest('hex');
}
async function siteSha(size) { return (await fetch(`${SITE}/sha/${size}`)).text(); }

async function addLink(page, url) {
  await page.click('#btnAdd');
  const ta = page.locator('#dlgBody textarea');
  await expect(ta).toBeVisible();
  await ta.fill(url);
  await ta.press('Enter');
}

// Search, Download all game parts, Save a web page, Saved pages and Resume all live in the "More" menu.
async function more(page, sel) { await page.click('#btnMore'); await page.click(sel); }
function row(page, name) { return page.locator('.qi', { hasText: name }); }

test.describe.configure({ mode: 'serial' });

test.beforeAll(async () => {
  for (const f of [HARNESS, SITE_EXE]) if (!fs.existsSync(f)) throw new Error('Build first: missing ' + f);
  browser = await chromium.launch();
  work = path.join(OUT, 'run-' + Date.now());
  fs.mkdirSync(path.join(work, 'data'), { recursive: true });
  fs.writeFileSync(path.join(work, 'data', 'settings.json'), JSON.stringify({
    downloadDir: path.join(work, 'dl'), connections: 8, maxActive: 3, scanFiles: true, askWhere: false, welcomed: true,
  }));
  site = spawn(SITE_EXE, ['-port', String(PORT), '-ftp', FTP], { stdio: 'ignore' });
  await waitHttp(`${SITE}/sha/1`);
  app = await launch();
});

test.afterAll(async () => {
  if (app) await closeApp(app).catch(() => {});
  if (site) site.kill();
  if (browser) await browser.close();
});

test('starts empty with a clear hint', async () => {
  const { page } = app;
  await expect(page.locator('#qempty')).toContainText('No downloads yet');
  await expect(page.locator('#bigLab')).toHaveText('Nothing downloading');
  await page.screenshot({ path: path.join(OUT, '1-empty.png') });
  expect(pageErrors).toEqual([]);
});

test('downloads a 30 MB file with exact bytes and a virus scan', async () => {
  const { page } = app;
  const size = 30 * 1024 * 1024;
  await addLink(page, `${SITE}/file/${size}/big.bin`);
  await expect(page.locator('#veil')).toBeHidden();
  const r = row(page, 'big.bin');
  await expect(r).toBeVisible();
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 90000 });
  await r.click();
  await expect(page.locator('#dInfo')).toContainText('Checked by Windows Defender'); // a line, not a box
  await expect(page.locator('#dBanners')).not.toContainText('Windows Defender');
  await expect(page.locator('#dMap i.c2')).toHaveCount(160);
  const file = path.join(work, 'dl', 'Other', 'big.bin');
  expect(await sha(file)).toBe(await siteSha(size));
  await expect(page.locator('#dInfo')).toContainText(await siteSha(size));
  await page.screenshot({ path: path.join(OUT, '2-done.png') });
});

test('pause and resume from the window keep the bytes right', async () => {
  const { page } = app;
  const size = 8 * 1024 * 1024;
  await addLink(page, `${SITE}/file/${size}/slow.bin?rate=262144`);
  const r = row(page, 'slow.bin');
  await r.click();
  await expect(page.locator('#dWorkers')).toBeVisible({ timeout: 15000 });
  await expect(page.locator('#dMap i.c1').first()).toBeVisible();
  await sleep(1500);
  await page.screenshot({ path: path.join(OUT, '3-running.png') });
  await page.locator('#dActions button', { hasText: 'Pause' }).click();
  await expect(r.locator('.qs')).toHaveText('Paused', { timeout: 10000 });
  await expect(page.locator('#dMeta')).toContainText('Paused at');
  await page.locator('#dActions button', { hasText: 'Resume' }).click();
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 90000 });
  expect(await sha(path.join(work, 'dl', 'Other', 'slow.bin'))).toBe(await siteSha(size));
});

test('a wrong link is explained, and a missing file shows a problem', async () => {
  const { page } = app;
  await addLink(page, 'hello there');
  await expect(page.locator('#dlgErr')).toContainText('not a download link');
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();

  await addLink(page, `${SITE}/gone`);
  const r = row(page, 'gone');
  await expect(r.locator('.qs.problem')).toBeVisible({ timeout: 15000 });
  await r.click();
  await expect(page.locator('#dBanners')).toContainText('not on the server');
  await expect(page.locator('#dActions button', { hasText: 'Refresh link' })).toBeVisible();
  await page.click('.chip[data-f="problem"]');
  await expect(page.locator('#cProblem')).toHaveText('1');
  await expect(row(page, 'big.bin')).toBeHidden();
  await page.click('.chip[data-f="all"]');
});

test('Ctrl+V with a link opens the add box already filled', async () => {
  const { page } = app;
  await page.evaluate(() => {
    const e = new ClipboardEvent('paste', { clipboardData: new DataTransfer() });
    e.clipboardData.setData('text', 'https://example.com/pasted.zip');
    document.dispatchEvent(e);
  });
  await expect(page.locator('#dlgBody textarea')).toHaveValue('https://example.com/pasted.zip');
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
});

test('remove asks first and keeps the file when asked to', async () => {
  const { page } = app;
  await row(page, 'big.bin').click();
  await page.locator('#dActions button', { hasText: 'Remove' }).click();
  await expect(page.locator('#dlg')).toContainText('Remove "big.bin"?');
  await page.locator('#dlgBtns button', { hasText: 'Remove from list' }).click();
  await expect(row(page, 'big.bin')).toHaveCount(0);
  expect(fs.existsSync(path.join(work, 'dl', 'Other', 'big.bin'))).toBe(true);
});

test('settings refuse impossible numbers and save good ones', async () => {
  const { page } = app;
  await page.click('#btnSettings');
  await expect(page.locator('#setDir')).toHaveValue(path.join(work, 'dl'));
  await page.click('#sp-downloads');
  await page.fill('#setConns', '99');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#dlgErr')).toContainText('1 to 32');
  await page.fill('#setConns', '12');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  await expect(page.locator('#toast')).toHaveText('Settings saved');
  const s = JSON.parse(fs.readFileSync(path.join(work, 'data', 'settings.json'), 'utf8'));
  expect(s.connections).toBe(12);
});

test('closing and reopening carries on where it stopped', async () => {
  let { page } = app;
  const size = 12 * 1024 * 1024;
  await addLink(page, `${SITE}/file/${size}/reopen.bin?rate=131072`);
  const r = row(page, 'reopen.bin');
  await expect(r.locator('.qs')).toContainText('/s', { timeout: 15000 });
  await sleep(3000);
  await closeApp(app);
  const saved = JSON.parse(fs.readFileSync(path.join(work, 'data', 'downloads.json'), 'utf8'));
  const d = saved.downloads.find((x) => x.fileName === 'reopen.bin');
  expect(d.status).toBe('waiting');
  const had = d.segments.reduce((a, s) => a + s.done, 0);
  expect(had).toBeGreaterThan(0);

  app = await launch();
  page = app.page;
  await expect(row(page, 'reopen.bin').locator('.qs.done')).toBeVisible({ timeout: 120000 });
  expect(await sha(path.join(work, 'dl', 'Other', 'reopen.bin'))).toBe(await siteSha(size));
});

test('Save box: asks before it starts, then saves with the chosen name and folder, and remembers it', async () => {
  const { page } = app;
  await page.click('#btnSettings');
  await expect(page.locator('#setAsk')).not.toBeChecked();
  await page.check('#setAsk');
  await expect(page.locator('#setFolders')).toContainText('None yet');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();

  const size = 1048576;
  await addLink(page, `${SITE}/file/${size}/report.pdf`);
  await expect(page.locator('#dlgTitle')).toHaveText('Save file');
  await expect(page.locator('#svName')).toHaveValue('report.pdf');
  await expect(page.locator('#svMeta')).toContainText('1.0 MB · Documents');
  await expect(page.locator('#svDir')).toHaveValue(path.join(work, 'dl', 'Documents'));
  await expect(row(page, 'report.pdf').locator('.qs')).toHaveText('Choose folder');
  await expect(page.locator('#svRemember')).not.toBeChecked();
  // Typing a name replaces the part before ".pdf" (it is pre-selected).
  await page.keyboard.type('Q1-report');
  await expect(page.locator('#svName')).toHaveValue('Q1-report.pdf');
  const mine = path.join(work, 'My docs');
  await page.fill('#svDir', mine);
  await expect(page.locator('#svRemember')).toBeChecked(); // a new folder: offered to remember it
  await expect(page.locator('#svRemember + span')).toHaveText('Always save Documents files in this folder');
  await page.screenshot({ path: path.join(OUT, '5-save-box.png') });
  await page.click('#svStart');
  await expect(page.locator('#veil')).toBeHidden();
  await expect(row(page, 'Q1-report.pdf').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(await sha(path.join(mine, 'Q1-report.pdf'))).toBe(await siteSha(size));
  const s = JSON.parse(fs.readFileSync(path.join(work, 'data', 'settings.json'), 'utf8'));
  expect(s.folders).toEqual({ Documents: mine });
});

test('Save box: suggests the remembered folder, warns about a taken name, Escape keeps it for later', async () => {
  const { page } = app;
  await addLink(page, `${SITE}/file/4096/Q1-report.pdf`);
  await expect(page.locator('#svDir')).toHaveValue(path.join(work, 'My docs'));
  await expect(page.locator('#svNote')).toBeVisible();
  await expect(page.locator('#svNote')).toContainText('saved as "Q1-report (1).pdf"');
  // Another type of file suggests that type's folder.
  await page.fill('#svName', 'Q1-report.zip');
  await expect(page.locator('#svDir')).toHaveValue(path.join(work, 'dl', 'Compressed'));
  await expect(page.locator('#svNote')).toBeHidden();
  await page.fill('#svName', 'Q1-report.pdf');
  await page.screenshot({ path: path.join(OUT, '6-save-box-taken.png') });
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
  const r = row(page, 'Q1-report (1).pdf');
  await expect(r.locator('.qs')).toHaveText('Paused');
  expect(fs.readFileSync(path.join(mine(), 'Q1-report.pdf')).length).toBe(1048576); // the old one is untouched
  await r.click();
  await page.locator('#dActions button', { hasText: 'Resume' }).click();
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(await sha(path.join(mine(), 'Q1-report (1).pdf'))).toBe(await siteSha(4096));
});
function mine() { return path.join(work, 'My docs'); }

test('Save box: Cancel throws the new download away; several links at once do not ask', async () => {
  const { page } = app;
  const before = await page.locator('.qi').count();
  await addLink(page, `${SITE}/file/4096/unwanted.bin`);
  await expect(page.locator('#svName')).toHaveValue('unwanted.bin');
  await page.click('#svCancel');
  await expect(page.locator('#veil')).toBeHidden();
  await expect(row(page, 'unwanted.bin')).toHaveCount(0);
  await expect(page.locator('.qi')).toHaveCount(before);

  await page.click('#btnAdd');
  await page.locator('#dlgBody textarea').fill(`${SITE}/file/2048/many-1.bin\n${SITE}/file/2048/many-2.bin`);
  await page.locator('#dlgBtns button', { hasText: 'Download' }).click();
  await expect(row(page, 'many-2.bin').locator('.qs.done')).toBeVisible({ timeout: 30000 });
  await expect(row(page, 'many-1.bin').locator('.qs.done')).toBeVisible({ timeout: 30000 });
  await expect(page.locator('#veil')).toBeHidden();
});

test('Settings lists remembered folders and can forget them and stop asking', async () => {
  const { page } = app;
  await page.click('#btnSettings');
  await expect(page.locator('#setFolders .frow')).toHaveCount(1);
  await expect(page.locator('#setFolders .frow')).toContainText('Documents');
  await page.screenshot({ path: path.join(OUT, '7-settings-folders.png') });
  await page.locator('#setFolders button', { hasText: 'Forget' }).click();
  await expect(page.locator('#setFolders')).toContainText('None yet');
  await page.uncheck('#setAsk');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  const s = JSON.parse(fs.readFileSync(path.join(work, 'data', 'settings.json'), 'utf8'));
  expect(s.folders).toEqual({});
  expect(s.askWhere).toBe(false);
  expect(s.connections).toBe(12); // other settings kept
});

// ---------- Grab from page ----------
async function openGrabFor(page, link) {
  await more(page, '#btnGrab');
  const inp = page.locator('#grabLink');
  await expect(inp).toBeVisible();
  await inp.fill(link);
  await inp.press('Enter');
  await expect(page.locator('#gveil')).toBeVisible({ timeout: 30000 });
}
const tab = (page, label) => page.locator('#gTabs button', { hasText: label });

test('Grab page: reads an article, shows its parts without the clutter', async () => {
  const { page } = app;
  await openGrabFor(page, `${SITE}/article`);
  await expect(page.locator('#gTitle')).toHaveText('Coffee Growing Guide');
  await expect(page.locator('#gNote')).toBeHidden();
  const doc = page.locator('#gDoc');
  await expect(doc.locator('h1')).toHaveText('Coffee Growing Guide');
  await expect(doc).toContainText('birthplace');
  await expect(doc).toContainText('Coffee is a gift from the highlands.');
  for (const junk of ['We use cookies', 'About us', 'A popular post', 'All rights reserved', 'Share this']) {
    await expect(doc).not.toContainText(junk);
  }
  // Text order: heading, then "What you need" before "Steps".
  const text = await doc.innerText();
  expect(text.indexOf('What you need')).toBeLessThan(text.indexOf('Steps'));
  await expect(doc.locator('.gtable td', { hasText: 'Sidama' })).toBeVisible();
  // The pictures of the text show in the preview (not blank, not "missing").
  await expect(doc.locator('figure img')).toHaveCount(2);
  for (const im of await doc.locator('figure img').all()) {
    await im.scrollIntoViewIfNeeded();
    await expect.poll(() => im.evaluate((n) => n.complete && n.naturalWidth), { timeout: 10000 }).toBeGreaterThan(0);
  }
  await expect(doc.locator('.gmissing')).toHaveCount(0);
  await doc.evaluate((n) => { n.parentElement.scrollTop = 0; });
  await page.screenshot({ path: path.join(OUT, '8-grab-text.png') });

  // Pictures: the big picture behind the small one is offered and ticked; icons hidden.
  await tab(page, 'Pictures').click();
  await expect(page.locator('.grow', { hasText: 'farm-full.jpg' }).locator('input')).toBeChecked();
  await expect(page.locator('.grow', { hasText: 'pixel.gif' })).toHaveCount(0);
  await page.locator('#gSmall input').uncheck();
  await expect(page.locator('.grow', { hasText: 'site-logo.png' })).toBeVisible();
  await page.locator('#gSmall input').check();
  await page.fill('#gFilter', 'beans');
  await expect(page.locator('.grow')).toHaveCount(1);
  await page.fill('#gFilter', '');
  await page.screenshot({ path: path.join(OUT, '9-grab-pictures.png') });

  // Documents and other files are ticked; links are not.
  await tab(page, 'Documents').click();
  await expect(page.locator('.grow', { hasText: 'coffee-guide.pdf' }).locator('input')).toBeChecked();
  await expect(page.locator('.grow', { hasText: 'planting-calendar.xlsx' }).locator('input')).toBeChecked();
  await tab(page, 'Links').click();
  await page.locator('#gSame input').check();
  await expect(page.locator('.grow', { hasText: 'partner.example.org' })).toHaveCount(0);
  await expect(page.locator('.grow', { hasText: 'a list of varieties' })).toBeVisible();
  await expect(page.locator('.grow input:checked')).toHaveCount(0);
  await tab(page, 'Tables').click();
  await expect(page.locator('.gcard')).toHaveCount(1);
  await expect(page.locator('.gcard')).toContainText('Yield by region');
  await expect(page.locator('#gSum')).toContainText('the page text');
  await expect(page.locator('#gSum')).toContainText('1 table');
});

test('Grab page: saves Word, Markdown, Excel and the files into neat folders', async () => {
  const { page } = app;
  const folder = path.join(work, 'Grabbed', 'Coffee');
  await page.fill('#gFolder', folder);
  await page.locator('#gfMd').check();
  await page.locator('#gfCsv').check();
  await expect(page.locator('#gfDocx')).toBeChecked();
  await expect(page.locator('#gfXlsx')).toBeChecked();
  await page.click('#gSave');
  const res = page.locator('#gResult');
  await expect(res).toBeVisible({ timeout: 60000 });
  await expect(res).toContainText('Saved');
  await expect(res).toContainText('added to your downloads');
  for (const f of ['Coffee Growing Guide.docx', 'Coffee Growing Guide.md', 'Tables.xlsx']) {
    await expect(res.locator('button', { hasText: f })).toBeVisible();
  }
  await page.screenshot({ path: path.join(OUT, '10-grab-saved.png') });
  await page.click('#gDone');
  await expect(page.locator('#gveil')).toBeHidden();

  // The files join the download list and land in their own sub-folders.
  for (const [name, size, sub] of [['coffee-guide.pdf', 65536, 'Documents'], ['planting-calendar.xlsx', 32768, 'Documents'],
    ['harvest.mp4', 131072, 'Videos'], ['photos.zip', 98304, 'Files']]) {
    await expect(row(page, name).locator('.qs.done')).toBeVisible({ timeout: 60000 });
    expect(await sha(path.join(folder, sub, name)), name).toBe(await siteSha(size));
  }
  await expect(row(page, 'farm-full.jpg').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(fs.statSync(path.join(folder, 'Pictures', 'farm-full.jpg')).size).toBeGreaterThan(1000);

  const docx = fs.readFileSync(path.join(folder, 'Coffee Growing Guide.docx'));
  expect(docx.subarray(0, 2).toString()).toBe('PK');
  const md = fs.readFileSync(path.join(folder, 'Coffee Growing Guide.md'), 'utf8');
  expect(md).toContain('# Coffee Growing Guide');
  expect(md).toContain('## What you need');
  expect(md).not.toContain('We use cookies');
  expect(fs.readdirSync(path.join(folder, 'Page pictures')).length).toBeGreaterThanOrEqual(2);
  expect(fs.readFileSync(path.join(folder, 'Tables.xlsx')).subarray(0, 2).toString()).toBe('PK');
  const csvs = fs.readdirSync(path.join(folder, 'Tables'));
  expect(csvs.length).toBe(1);
  expect(fs.readFileSync(path.join(folder, 'Tables', csvs[0]), 'utf8')).toContain('Sidama');
  const sources = fs.readFileSync(path.join(folder, 'Sources.csv'), 'utf8');
  expect(sources).toContain(`${SITE}/article`);
  // The chosen formats are remembered for next time.
  await more(page, '#btnGrab');
  await page.locator('#grabLink').fill(`${SITE}/article`);
  await page.locator('#grabLink').press('Enter');
  await expect(page.locator('#gveil')).toBeVisible({ timeout: 30000 });
  await expect(page.locator('#gfMd')).toBeChecked();
  await expect(page.locator('#gfCsv')).toBeChecked();
});

test('Grab page: fits the smallest window; Escape closes it', async () => {
  const { page } = app;
  await page.setViewportSize({ width: 900, height: 600 });
  await sleep(300);
  for (const t of ['Page text', 'Pictures']) {
    await tab(page, t).click();
    const bad = await page.evaluate(() => {
      const out = [];
      const r = document.querySelector('#grab').getBoundingClientRect();
      if (r.right > innerWidth || r.bottom > innerHeight || r.left < 0 || r.top < 0) out.push('panel outside the window');
      const f = document.querySelector('#gSave').getBoundingClientRect();
      if (f.bottom > innerHeight || f.right > innerWidth) out.push('Grab button off screen');
      for (const b of document.querySelectorAll('#grab button')) {
        if (b.offsetParent && b.scrollWidth > b.clientWidth + 1) out.push('button text cut: ' + b.textContent.trim());
      }
      if (document.documentElement.scrollWidth > document.documentElement.clientWidth) out.push('page scrolls sideways');
      return out;
    });
    expect(bad, t).toEqual([]);
  }
  await page.screenshot({ path: path.join(OUT, '11-grab-small.png') });
  await page.keyboard.press('Escape');
  await expect(page.locator('#gveil')).toBeHidden();
  await page.setViewportSize({ width: 1180, height: 760 });
});

test('Grab page: a page built by scripts is read with a hidden Chrome; a broken link is explained', async () => {
  const { page } = app;
  await openGrabFor(page, `${SITE}/js-page`);
  await expect(page.locator('#gDoc')).toContainText('Only a real browser sees it.');
  await expect(page.locator('#gSub')).toContainText('read with a hidden Chrome');
  await expect(page.locator('#gNote')).toBeHidden();
  await tab(page, 'Documents').click();
  await expect(page.locator('.grow', { hasText: 'js-made.pdf' })).toBeVisible();
  await page.click('#gCancel');
  await expect(page.locator('#gveil')).toBeHidden();

  await more(page, '#btnGrab');
  await page.locator('#grabLink').fill(`${SITE}/file/2048/thing.zip`);
  await page.locator('#grabLink').press('Enter');
  await expect(page.locator('#dlgErr')).toContainText('file, not a web page');
  await page.locator('#grabLink').fill('not a link');
  await page.locator('#grabLink').press('Enter');
  await expect(page.locator('#dlgErr')).toContainText('not a web link');
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
  expect(pageErrors).toEqual([]);
});

test('Follow links: reads the linked pages of the site and puts them together', async () => {
  const { page } = app;
  await openGrabFor(page, `${SITE}/site/`);
  await expect(page.locator('#gTitle')).toHaveText('Tea Handbook');
  await page.click('#gFollow');
  await expect(page.locator('#gFollowBox')).toBeVisible();
  await expect(page.locator('#gDepth1')).toBeChecked();
  await page.locator('#gDepth2').check();
  await page.fill('#gMax', '50');
  await expect(page.locator('#gUnder')).toBeChecked();
  await expect(page.locator('.gunder code')).toHaveText(`${SITE}/site/`);
  await page.screenshot({ path: path.join(OUT, '12-follow-options.png') });
  // A silly number is refused.
  await page.fill('#gMax', '0');
  await page.click('#gFollowStart');
  await expect(page.locator('#toast')).toContainText('between 1 and 200');
  await page.fill('#gMax', '50');
  await page.click('#gFollowStart');
  await expect(page.locator('#gSub')).toContainText('6 pages', { timeout: 60000 });
  await expect(page.locator('#gFollow')).toBeHidden();
  const doc = page.locator('#gDoc');
  for (const t of ['Tea Handbook', 'Green tea', 'Black tea', 'Matcha', 'Assam']) await expect(doc.locator('h1', { hasText: t })).toBeVisible();
  await expect(doc).toContainText('Oolong is partly oxidised'); // a script-built page, read with the hidden Chrome
  await expect(doc).not.toContainText('Elsewhere'); // outside /site/
  await expect(doc).not.toContainText('only a deep follow finds it'); // the depth 3 page was not read
  await expect(tab(page, 'Tables')).toContainText('1/1');
  await tab(page, 'Documents').click();
  await expect(page.locator('.grow', { hasText: 'green-guide.pdf' })).toHaveCount(1);
  const visits = await (await fetch(`${SITE}/site-visits`)).json();
  expect(visits['/site/logout'] || 0).toBe(0);
  expect(visits['/other/page'] || 0).toBe(0);
  expect(visits['/site/deep/deeper'] || 0).toBe(0);
  await tab(page, 'Page text').click();
  await page.screenshot({ path: path.join(OUT, '13-follow-result.png') });
});

test('Offline copy: the saved pages open without internet, with pictures, look and working links', async () => {
  const { page } = app;
  const folder = path.join(work, 'Grabbed', 'Tea');
  await page.fill('#gFolder', folder);
  await page.locator('#gfOffline').check();
  await expect(page.locator('#gSum')).toContainText('an offline copy of 6 pages');
  await page.click('#gSave');
  await expect(page.locator('#gResult')).toBeVisible({ timeout: 90000 });
  await expect(page.locator('#gOpenOffline')).toBeVisible();
  await expect(page.locator('#gResult .banner')).toHaveCount(0);
  await page.screenshot({ path: path.join(OUT, '14-offline-saved.png') });
  await page.click('#gDone');
  const start = path.join(folder, 'Offline copy', 'Start here.html');
  expect(fs.existsSync(start)).toBe(true);
  expect(fs.readFileSync(path.join(folder, 'Sources.csv'), 'utf8')).toContain(`${SITE}/site/deep/assam`);

  // Open it in a browser that cannot reach any web site.
  const ctx = await browser.newContext({ viewport: { width: 1000, height: 700 } });
  await ctx.route(/^https?:\/\//, (r) => r.abort());
  const off = await ctx.newPage();
  await off.goto('file:///' + start.replaceAll('\\', '/'));
  await expect(off.locator('li')).toHaveCount(6);
  await off.getByText('Open the first page').click();
  await expect(off.locator('h1')).toHaveText('Tea Handbook');
  await expect.poll(() => off.locator('main img').evaluate((n) => n.complete && n.naturalWidth)).toBeGreaterThan(0);
  expect(await off.locator('h1').evaluate((n) => getComputedStyle(n).color)).toBe('rgb(45, 90, 39)'); // the site's style sheet
  await off.screenshot({ path: path.join(OUT, '15-offline-page.png') });
  await off.locator('main a', { hasText: 'Black tea' }).click();
  await expect(off.locator('h1')).toHaveText('Black tea');
  await off.locator('main a', { hasText: 'Assam' }).click();
  await expect(off.locator('h1')).toHaveText('Assam');
  expect(off.url()).toContain('#history');
  await off.goBack(); await off.goBack();
  await off.locator('main a', { hasText: 'Oolong tea' }).click();
  await expect(off.locator('body')).toContainText('Oolong is partly oxidised'); // as the hidden Chrome saw it
  await ctx.close();
});

test('Saving shows what it is doing and how far it is; Stop ends it and keeps what is saved', async () => {
  const { page } = app;
  const prep = async (name) => {
    await openGrabFor(page, `${SITE}/site/gallery`);
    await tab(page, 'Pictures').click();
    await page.click('#gNone'); // no downloads, only the documents and the offline copy
    await page.fill('#gFolder', path.join(work, 'Grabbed', name));
    await page.locator('#gfOffline').check();
    await page.click('#gSave');
    await expect(page.locator('#gSaving')).toBeVisible();
    await expect(page.locator('#gSaveStage')).toContainText(/ of \d+/, { timeout: 15000 });
  };
  await prep('Gallery');
  await page.screenshot({ path: path.join(OUT, '17-saving-progress.png') });
  await expect(page.locator('#gResult')).toBeVisible({ timeout: 60000 });
  await expect(page.locator('#gResult .banner')).toHaveCount(0);
  await page.click('#gDone');

  await prep('Gallery stopped');
  const t0 = Date.now();
  await page.click('#gSaveStop');
  await expect(page.locator('#gResult')).toBeVisible({ timeout: 5000 });
  expect(Date.now() - t0).toBeLessThan(5000);
  await expect(page.locator('#gResult .banner')).toContainText('You stopped the saving');
  await page.click('#gDone');
  await expect(page.locator('#gveil')).toBeHidden();
});

test('Follow links: the options fit the smallest window', async () => {
  const { page } = app;
  await page.setViewportSize({ width: 900, height: 600 });
  await openGrabFor(page, `${SITE}/site/`);
  await page.click('#gFollow');
  const bad = await page.evaluate(() => {
    const out = [];
    const b = document.querySelector('#gFollowStart').getBoundingClientRect();
    const body = document.querySelector('#gBody').getBoundingClientRect();
    if (b.bottom > body.bottom + 1) out.push('Start button hidden below');
    if (document.documentElement.scrollWidth > document.documentElement.clientWidth) out.push('page scrolls sideways');
    for (const x of document.querySelectorAll('#grab button')) if (x.offsetParent && x.scrollWidth > x.clientWidth + 1) out.push('button text cut: ' + x.textContent.trim());
    return out;
  });
  expect(bad).toEqual([]);
  // The number box matches the dark window (it was once plain white).
  expect(await page.locator('#gMax').evaluate((n) => getComputedStyle(n).backgroundColor)).not.toBe('rgb(255, 255, 255)');
  await page.screenshot({ path: path.join(OUT, '16-follow-small.png') });
  await page.click('#gFollowBack');
  await expect(page.locator('#gDoc')).toBeVisible();
  await expect(page.locator('#gFoot')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.locator('#gveil')).toBeHidden();
  await page.setViewportSize({ width: 1180, height: 760 });
});

// A game in parts on a file host, with no Chrome connected (no extension in
// this test): the parts are offered together, nothing else is ticked for the
// normal Grab, and once added they wait for their links and say they need
// Chrome, instead of saving the host's web pages as the files.
test('Game parts: grouped, ticked, and waiting for Chrome when it is not there', async () => {
  const { page } = app;
  await page.setViewportSize({ width: 900, height: 600 });
  await openGrabFor(page, `${SITE}/paste/#secret-key`);
  // Opened with "Save a web page": the bar offers the game.
  await page.click('#gShowParts');
  await expect(page.locator('#gParts')).toBeVisible();
  await expect(page.locator('#gFoot')).toBeHidden();
  await expect(page.locator('.gset .gsethead .gname')).toHaveText('Tea Quest');
  await expect(page.locator('#gPartsGo0')).toHaveText('Download 7 parts');
  // The parts are not also ticked for the normal "Grab" of the page.
  await page.click('#gWhole');
  await tab(page, 'Other files').click();
  await expect(tab(page, 'Other files')).toContainText('0/7');
  await expect(page.locator('#gFoot')).toBeVisible();
  await page.click('#gShowParts');
  await page.click('#gPartsNone');
  await expect(page.locator('#gPartsGo0')).toBeDisabled();
  for (const n of ['part1.rar', 'part2.rar']) await page.locator('.gset .grow', { hasText: n }).locator('input').check();
  const fitBad = await page.evaluate(() => {
    const out = [];
    const b = document.querySelector('#gPartsGo0').getBoundingClientRect();
    if (b.width === 0) out.push('Download button not shown');
    if (document.documentElement.scrollWidth > document.documentElement.clientWidth) out.push('page scrolls sideways');
    return out;
  });
  expect(fitBad).toEqual([]);
  await page.screenshot({ path: path.join(OUT, '17-game-parts-small.png') });
  const folder = path.join(work, 'Games', 'Tea Quest');
  await page.fill('#gSetFolder0', folder);
  await page.click('#gPartsGo0');
  await expect(page.locator('#gPartsResult')).toContainText('2 parts of Tea Quest added');
  await expect(page.locator('#gPartsResult')).toContainText('not connected');
  await page.click('#gDone');
  const r = row(page, 'part1.rar');
  await expect(r.locator('.qs')).toHaveText('Getting link');
  await expect(page.locator('#partsBar')).toContainText('2 parts wait for Chrome', { timeout: 10000 });
  // The whole message shows (it once ran off the edge of the list).
  expect(await page.locator('#partsBar').evaluate((e) => e.scrollWidth <= e.clientWidth + 1 && e.getBoundingClientRect().right <= e.parentElement.getBoundingClientRect().right + 1)).toBe(true);
  await r.click();
  await expect(page.locator('#dMeta')).toContainText('Part of Tea Quest');
  await page.screenshot({ path: path.join(OUT, '18-parts-wait-for-chrome.png') });
  await page.waitForTimeout(1500);
  expect(fs.existsSync(path.join(folder, 'Tea_Quest_--_fitgirl-repacks.site_--_.part1.rar'))).toBe(false); // no web page saved as the file
  // Remove them (they would wait for ever in this test).
  for (const n of ['part1.rar', 'part2.rar']) {
    await row(page, n).click();
    await page.locator('#dActions button', { hasText: 'Remove' }).click();
    await page.locator('#dlgBtns button.primary', { hasText: 'Remove' }).click();
    await expect(row(page, n)).toHaveCount(0);
  }
  await expect(page.locator('#partsBar')).toBeHidden({ timeout: 10000 });
  await page.setViewportSize({ width: 1180, height: 760 });
});

// ---------- Videos (the fake video site: picture and sound apart, like YouTube) ----------
const FFMPEG = process.env.SWIFTGET_FFMPEG || 'D:\\Tools\\ffmpeg\\bin\\ffmpeg.exe';
function streamsOf(file) {
  const r = spawnSync(FFMPEG, ['-hide_banner', '-i', file], { encoding: 'utf8' });
  const kinds = [...r.stderr.matchAll(/Stream #\d+:\d+[^:]*: (Video|Audio)/g)].map((m) => m[1]).join('+');
  const d = r.stderr.match(/Duration: (\d+):(\d+):([\d.]+)/);
  return { kinds, secs: d ? (+d[1]) * 3600 + (+d[2]) * 60 + parseFloat(d[3]) : 0 };
}
async function openVideoFor(page, link) {
  await page.click('#btnAdd');
  await page.locator('#dlgBody textarea').fill(link);
  await page.locator('#dlgBody textarea').press('Enter');
}

test('Video: the box shows the qualities; the chosen one downloads with picture and sound joined', async () => {
  const { page } = app;
  await openVideoFor(page, `${SITE}/video/Green-Tea.mpd`);
  await expect(page.locator('#vTitle')).toHaveText('Green-Tea', { timeout: 60000 });
  await expect(page.locator('#vQuality .vqrow')).toHaveText([/480p/, /240p/, /Sound only \(MP3\)/, /Sound only \(M4A/]);
  await expect(page.locator('#vq-480')).toBeChecked(); // best up to 1080p
  await expect(page.locator('#vFolder')).toHaveValue(/\\Videos$/);
  await page.screenshot({ path: path.join(OUT, '19-video-box.png') });
  await page.check('#vq-240');
  const folder = path.join(work, 'My videos');
  await page.fill('#vFolder', folder);
  await page.click('#vGo');
  await expect(page.locator('#veil')).toBeHidden();
  await expect(row(page, 'Green-Tea.mp4').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  const f = path.join(folder, 'Green-Tea.mp4');
  expect(streamsOf(f).kinds).toBe('Video+Audio');
  expect(fs.readdirSync(folder)).toEqual(['Green-Tea.mp4']); // no leftovers
  await row(page, 'Green-Tea.mp4').click();
  await expect(page.locator('#dInfo')).toContainText('Green-Tea.mpd'); // the page link, not a stream
  await expect(page.locator('#dActions')).not.toContainText('Refresh link');
});

test('Video: sound only as MP3, and only a piece of it', async () => {
  const { page } = app;
  await openVideoFor(page, `${SITE}/video/Oolong.mpd`);
  await expect(page.locator('#vTitle')).toHaveText('Oolong', { timeout: 60000 });
  await page.check('#vq-mp3');
  await expect(page.locator('#vFolder')).toHaveValue(/\\Music$/);
  await page.fill('#vFrom', '0:01');
  await page.fill('#vTo', 'soon');
  await page.click('#vGo');
  await expect(page.locator('#dlgErr')).toContainText('To: write a time');
  await page.fill('#vTo', '0:00.5');
  await page.click('#vGo');
  await expect(page.locator('#dlgErr')).toContainText('must come after its start');
  await page.fill('#vTo', '0:03');
  await page.click('#vGo');
  await expect(row(page, 'Oolong.mp3').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  const music = fs.readdirSync(path.join(work, 'dl', 'Music'));
  expect(music).toContain('Oolong.mp3');
  const s = streamsOf(path.join(work, 'dl', 'Music', 'Oolong.mp3'));
  expect(s.kinds).toBe('Audio');
  expect(s.secs).toBeGreaterThan(1.5);
  expect(s.secs).toBeLessThan(3);
});

test('Video: a playlist downloads the ticked videos, numbered, into its own folder', async () => {
  const { page } = app;
  await openVideoFor(page, `http://localhost:${PORT}/video/feed.xml`);
  await expect(page.locator('#vTitle')).toHaveText('Tea Videos', { timeout: 60000 });
  await expect(page.locator('#vList .vrow')).toHaveCount(3);
  await page.locator('#vList .vrow', { hasText: 'Black tea' }).locator('input').uncheck();
  await expect(page.locator('#vGo')).toHaveText('Download 2 videos');
  await expect(page.locator('#vFolder')).toHaveValue(/\\Videos\\Tea Videos$/);
  await page.screenshot({ path: path.join(OUT, '20-video-playlist.png') });
  await page.click('#vGo');
  await expect(row(page, '01 - Green tea.mp4').locator('.qs.done')).toBeVisible({ timeout: 90000 });
  await expect(row(page, '02 - Oolong.mp4').locator('.qs.done')).toBeVisible({ timeout: 90000 });
  await expect(page.locator('#setDone')).toContainText('All 2 videos of Tea Videos are downloaded');
  expect(fs.readdirSync(path.join(work, 'dl', 'Videos', 'Tea Videos')).sort()).toEqual(['01 - Green tea.mp4', '02 - Oolong.mp4']);
  await page.locator('#setDone button', { hasText: 'OK' }).click();
});

test('Video: a channel shows its lists with ticks; open one to tick single videos; each list gets its own folder', async () => {
  const { page } = app;
  await openVideoFor(page, `http://localhost:${PORT}/channel/@tea`);
  await expect(page.locator('#vTitle')).toHaveText('Tea Channel', { timeout: 60000 });
  await expect(page.locator('#vTree .vsec')).toHaveCount(2);
  await expect(page.locator('#vSec0')).toBeChecked(); // the channel's own videos, ticked at first
  await expect(page.locator('#vSec1')).not.toBeChecked(); // its playlist, not
  await expect(page.locator('#vCount')).toHaveText('1 list ticked · 2 videos');
  // Open "Videos" and untick one video: the list's tick shows "some".
  await page.click('#vSecOpen0');
  await expect(page.locator('#vTree .vrow')).toHaveCount(2);
  await page.locator('#vTree .vrow', { hasText: 'Oolong' }).locator('input').uncheck();
  expect(await page.locator('#vSec0').evaluate((c) => c.indeterminate)).toBe(true);
  // Open the playlist: its videos are looked up, then tick just one of them.
  await page.click('#vSecOpen1');
  await expect(page.locator('#vTree .vrow')).toHaveCount(5, { timeout: 60000 });
  await page.locator('#vTree .vrow', { hasText: 'Black tea' }).locator('input').check();
  await expect(page.locator('#vCount')).toHaveText('2 lists ticked · 2 videos');
  await expect(page.locator('#vGo')).toHaveText('Download 2 videos');
  await page.screenshot({ path: path.join(OUT, '20b-video-channel.png') });
  // Nothing spills, even with the lists open.
  expect(await page.evaluate(spills)).toEqual([]);
  await page.click('#vGo');
  await expect(row(page, '01 - Black tea.mp4').locator('.qs.done')).toBeVisible({ timeout: 90000 });
  const top = path.join(work, 'dl', 'Videos', 'Tea Channel');
  await expect.poll(() => fs.existsSync(path.join(top, 'Videos', '01 - Green tea.mp4')), { timeout: 90000 }).toBe(true);
  expect(fs.readdirSync(path.join(top, 'Videos'))).toEqual(['01 - Green tea.mp4']);
  expect(fs.readdirSync(path.join(top, 'Tea videos'))).toEqual(['01 - Black tea.mp4']);
  if (await page.locator('#setDone').isVisible()) await page.locator('#setDone button', { hasText: 'OK' }).click();
});

test('Video: a remembered quality starts without the box; Settings can switch asking back on', async () => {
  const { page } = app;
  await openVideoFor(page, `${SITE}/video/Black-Tea.m3u8`); // only in pieces: yt-dlp downloads it itself
  await expect(page.locator('#vTitle')).toHaveText('Black-Tea', { timeout: 60000 });
  await page.check('#vRemember');
  await page.click('#vGo');
  await expect(row(page, 'Black-Tea.mp4').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(streamsOf(path.join(work, 'dl', 'Videos', 'Black-Tea.mp4')).kinds).toBe('Video+Audio');

  // Next video: no box, it just starts.
  await openVideoFor(page, `${SITE}/video/Green-Tea.mpd`);
  // It is already in the list (first video test): asked first, then downloaded again.
  await expect(page.locator('#dlgTitle')).toHaveText('Already in your list');
  await page.locator('#dlgBtns button', { hasText: 'Download again' }).click();
  await expect(page.locator('#toast')).toContainText('Downloading "Green-Tea"', { timeout: 60000 });
  await expect(page.locator('#veil')).toBeHidden();
  await expect(row(page, 'Green-Tea (1).mp4').or(row(page, 'Green-Tea.mp4').nth(1))).toBeVisible();

  await page.click('#btnSettings');
  await page.click('#sp-videos');
  await expect(page.locator('#setVideo')).toContainText('Ready. yt-dlp');
  await expect(page.locator('#setVideoQuality')).toContainText('without asking');
  await page.click('#setVideoForget');
  await expect(page.locator('#setVideoQuality')).toContainText('asks which quality');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  const st = JSON.parse(fs.readFileSync(path.join(work, 'data', 'settings.json'), 'utf8'));
  expect(st.videoQuality || '').toBe('');
});

test('Video: a link without a video is explained in plain words', async () => {
  const { page } = app;
  await openVideoFor(page, `${SITE}/video/missing.mpd`);
  await expect(page.locator('#dlgErr')).toBeVisible({ timeout: 60000 });
  await expect(page.locator('#dlgErr')).not.toContainText('ERROR:');
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
});

// ---------- Torrents (a fake swarm on this computer: see internal/testpage/torrent.go) ----------
async function torSha(rel) { return (await fetch(`${SITE}/torrent/sha/${rel.split('/').map(encodeURIComponent).join('/')}`)).text(); }
// visibleFiles: the files Explorer shows (not hidden ones), "/" between folders, sorted.
function visibleFiles(root) {
  const r = spawnSync('powershell', ['-NoProfile', '-Command',
    "Get-ChildItem -LiteralPath $env:ROOT -Recurse -File | ForEach-Object { $_.FullName.Substring($env:ROOT.Length + 1) }"],
  { env: { ...process.env, ROOT: root }, encoding: 'utf8' });
  return r.stdout.split(/\r?\n/).filter(Boolean).map((l) => l.replaceAll('\\', '/')).sort((a, b) => a.localeCompare(b, 'en', { sensitivity: 'base' }));
}
function tick(page, p) { return page.getByRole('checkbox', { name: p, exact: true }); }

test('Torrent: a magnet link shows its files as a tree; Only English; only the ticked files download', async () => {
  const { page } = app;
  const magnet = await (await fetch(`${SITE}/torrent/Tea-Quest.magnet`)).text();
  await addLink(page, magnet);
  await expect(page.locator('#tName')).toHaveText('Tea Quest', { timeout: 60000 });
  await expect(page.locator('#tCount')).toHaveText(/^Ticked 10 of 10 files · 18\.5 MB of 18\.5 MB$/);
  await expect(page.locator('#tFolder')).toHaveValue(/\\Torrents$/);
  // Folders first, with their sizes; language packs are marked.
  await expect(page.locator('#tTree .tfolder .tn')).toHaveText(['_Redist', 'Data', 'Languages', 'English', 'Spanish', 'MD5']);
  await expect(page.locator('.trow[data-path="fg-selective-french.bin"] .tlang')).toHaveText('French');
  await expect(page.locator('.trow[data-path="Data"] .tsize')).toHaveText('9.0 MB');
  await page.click('#tEnglish');
  for (const p of ['fg-selective-french.bin', 'fg-selective-german.bin', 'Languages/Spanish/speech.pak']) await expect(tick(page, p)).not.toBeChecked();
  for (const p of ['fg-selective-english.bin', 'Languages/English/speech.pak', 'setup.exe']) await expect(tick(page, p)).toBeChecked();
  // A folder that is half ticked shows a dash.
  expect(await tick(page, 'Languages').evaluate((c) => c.indeterminate)).toBe(true);
  await tick(page, '_Redist').uncheck();
  await expect(page.locator('#tCount')).toHaveText(/^Ticked 6 of 10 files · 12\.0 MB of 18\.5 MB$/);
  // A folder can be closed.
  await page.locator('.trow[data-path="Data"] .ttwist').click();
  await expect(page.locator('.trow[data-path="Data/game.bin"]')).toHaveCount(0);
  await page.locator('.trow[data-path="Data"] .ttwist').click();
  await page.screenshot({ path: path.join(OUT, '24-torrent-box.png') });
  const folder = path.join(work, 'Games');
  await page.fill('#tFolder', folder);
  await page.click('#tGo');
  await expect(page.locator('#veil')).toBeHidden();
  const r = row(page, 'Tea Quest');
  await r.click();
  await expect(page.locator('#dMeta')).toContainText(/people|person|Looking for people/);
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 90000 });
  const top = path.join(folder, 'Tea Quest');
  for (const p of ['setup.exe', 'Data/game.bin', 'fg-selective-english.bin', 'Languages/English/speech.pak', 'MD5/checksum.md5']) {
    expect(await sha(path.join(top, ...p.split('/'))), p).toBe(await torSha('Tea Quest/' + p));
  }
  // What Explorer shows: only the ticked files (bits of unticked ones are hidden while it shares back).
  expect(visibleFiles(top)).toEqual(['Data/game.bin', 'Data/textures.bin', 'fg-selective-english.bin', 'Languages/English/speech.pak', 'MD5/checksum.md5', 'setup.exe']);
  await expect(page.locator('#dInfo')).toContainText('6 of 10 ticked');
  await expect(page.locator('#dInfo')).toContainText('magnet:?xt=urn:btih:');
  await expect(page.locator('#dActions')).toContainText('Choose files');
  await expect(page.locator('#dActions')).not.toContainText('Refresh link');
  await page.screenshot({ path: path.join(OUT, '25-torrent-done.png') });
});

test('Torrent: Choose files adds a file later; the torrent downloads just that', async () => {
  const { page } = app;
  await row(page, 'Tea Quest').click();
  await page.click('#chooseFiles');
  await expect(page.locator('#tCount')).toHaveText(/^Ticked 6 of 10 files/);
  await expect(page.locator('.trow[data-path="setup.exe"] .tdone')).toHaveText('done');
  await tick(page, 'Languages/Spanish/speech.pak').check();
  await expect(page.locator('#tGo')).toHaveText('Save the ticks');
  // "Get first": only on ticked files that are not done yet.
  const fb = page.locator('.trow[data-path="Languages/Spanish/speech.pak"] .tfirst');
  await expect(fb).toHaveText('Get first');
  await expect(page.locator('.trow[data-path="setup.exe"] .tfirst')).toHaveCount(0);
  await fb.click();
  await expect(fb).toHaveText('First ✓');
  await expect(fb).toHaveAttribute('aria-pressed', 'true');
  await page.screenshot({ path: path.join(OUT, '26-torrent-choose.png') });
  await page.click('#tGo');
  await expect(page.locator('#veil')).toBeHidden();
  const f = path.join(work, 'Games', 'Tea Quest', 'Languages', 'Spanish', 'speech.pak');
  await expect.poll(() => fs.existsSync(f), { timeout: 60000 }).toBe(true);
  await expect(row(page, 'Tea Quest').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  expect(await sha(f)).toBe(await torSha('Tea Quest/Languages/Spanish/speech.pak'));
  await expect(page.locator('#dInfo')).toContainText('7 of 10 ticked');
});

test('Torrent: a link to a .torrent file; one file goes in the Torrents folder', async () => {
  const { page } = app;
  await addLink(page, `${SITE}/torrent/Tea-Film.torrent`);
  await expect(page.locator('#tName')).toHaveText('Tea Film.mkv', { timeout: 30000 });
  await expect(page.locator('#tCount')).toHaveText(/^Ticked 1 of 1 file · /);
  await expect(page.locator('#tEnglish')).toHaveCount(0); // no language packs
  await page.click('#tGo');
  await expect(row(page, 'Tea Film.mkv').locator('.qs.done')).toBeVisible({ timeout: 60000 });
  const f = path.join(work, 'dl', 'Torrents', 'Tea Film.mkv');
  expect(await sha(f)).toBe(await torSha('Tea Film.mkv'));
  // The same torrent twice is refused in plain words.
  await addLink(page, `${SITE}/torrent/Tea-Film.torrent`);
  await page.click('#tGo');
  await expect(page.locator('#dlgErr')).toContainText('already in the list');
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
});

test('Torrent: Watch now plays a video while the torrent is still downloading', async () => {
  const { page } = app;
  await addLink(page, `${SITE}/torrent/Tea-Show.torrent`); // shared slowly (256 KB a second)
  await expect(page.locator('#tName')).toHaveText('Tea Show', { timeout: 30000 });
  await page.click('#tGo');
  const r = row(page, 'Tea Show');
  await r.click();
  await expect(page.locator('#watchNow')).toBeVisible();
  await page.click('#watchNow');
  await expect(page.locator('#wList .wrow')).toHaveCount(2);
  await page.locator('#wList .wrow', { hasText: 'Episode 1.webm' }).getByRole('button', { name: 'Watch' }).click();
  const player = page.locator('#player');
  await expect(player).toBeVisible();
  await expect.poll(() => player.evaluate((v) => v.currentTime), { timeout: 30000 }).toBeGreaterThan(1);
  // It plays before the torrent is finished.
  const v = await page.evaluate(() => window.go.bridge.App.Snapshot());
  const show = v.downloads.find((d) => d.fileName === 'Tea Show');
  expect(show.status).not.toBe('done');
  expect(show.downloaded).toBeLessThan(show.size);
  expect(await player.evaluate((v) => v.videoWidth)).toBe(320);
  await expect(page.locator('#playErr')).toBeHidden();
  await page.screenshot({ path: path.join(OUT, '27-torrent-watch.png') });
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
  await expect(page.locator('#player')).toHaveCount(0); // stopped, not playing on behind the scenes
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 60000 });
  // Finished: it plays from the disk.
  await page.click('#watchNow');
  await page.locator('#wList .wrow', { hasText: 'Episode 2.webm' }).getByRole('button', { name: 'Watch' }).click();
  await expect.poll(() => page.locator('#player').evaluate((v) => v.currentTime), { timeout: 20000 }).toBeGreaterThan(0.5);
  await page.keyboard.press('Escape');
});

// ---------- Stage 6: speed limit, schedule, when done, clipboard ----------
async function setSettings(page, change) {
  await page.evaluate(async (c) => {
    const s = await window.go.bridge.App.GetSettings();
    await window.go.bridge.App.SaveSettings({ ...s, ...c });
  }, change);
}
function viewOf(page, name) {
  return page.evaluate(async (n) => (await window.go.bridge.App.Snapshot()).downloads.find((d) => d.fileName === n), name);
}

test('Settings: a speed limit, a schedule and the clipboard watcher are kept; outside the times downloads wait', async () => {
  const { page } = app;
  await page.click('#btnSettings');
  await page.click('#sp-speed');
  await page.fill('#setLimit', '300');
  await page.check('#setSchedOn');
  // A time window that is surely not now (it ends one minute from now... no: it starts in 2 hours).
  const now = new Date();
  const hh = (h) => String((now.getHours() + h + 24) % 24).padStart(2, '0') + ':00';
  await page.fill('#setFrom', hh(2));
  await page.fill('#setTo', hh(3));
  await page.screenshot({ path: path.join(OUT, '28-settings-speed-schedule.png') });
  await page.click('#sp-general');
  await page.check('#setClip');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('#veil')).toBeHidden();
  await expect(page.locator('#bigLab')).toContainText('limit 300 KB/s');
  await page.click('#btnSettings');
  await expect(page.locator('#setClip')).toBeChecked();
  await page.click('#sp-speed');
  await expect(page.locator('#setLimit')).toHaveValue('300');
  await expect(page.locator('#setSchedOn')).toBeChecked();
  await expect(page.locator('#setFrom')).toHaveValue(hh(2));
  await page.getByRole('button', { name: 'Cancel' }).click();
  await addLink(page, `${SITE}/file/200000/later.bin`);
  const r = row(page, 'later.bin');
  await r.click();
  await expect(page.locator('#dMeta')).toContainText('Waiting');
  await expect(page.locator('#dBanners')).toContainText('Waiting for the time you set');
  await expect(page.locator('#bigLab')).toContainText('Waiting for ' + hh(2));
  await sleep(1500);
  expect((await viewOf(page, 'later.bin')).status).toBe('waiting');
  // Schedule off: it starts at once.
  await setSettings(page, { scheduleOn: false, speedLimit: 0, watchClipboard: false });
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 30000 });
  await expect(page.locator('#bigLab')).not.toContainText('limit'); // the top line follows the settings
});

test('Limit speed on one download: it stays under its limit; the button shows it', async () => {
  const { page } = app;
  await addLink(page, `${SITE}/file/${6 << 20}/limited.bin?rate=65536`);
  const r = row(page, 'limited.bin');
  await r.click();
  await page.click('#limitBtn');
  await page.getByRole('button', { name: '250 KB/s' }).click();
  await expect(page.locator('#limitKB')).toHaveValue('250');
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('#limitBtn')).toHaveText('Limit: 250 KB/s');
  await expect(page.locator('#dInfo')).toContainText('250 KB/s (its own)');
  await sleep(4000);
  const v = await viewOf(page, 'limited.bin');
  expect(v.speed).toBeLessThan(330 * 1024);
  expect(v.speed).toBeGreaterThan(100 * 1024);
  await page.click('#limitBtn');
  await page.getByRole('button', { name: 'No limit' }).click();
  await page.getByRole('button', { name: 'Save', exact: true }).click();
  await expect(page.locator('#limitBtn')).toHaveText('Limit speed');
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 30000 });
});

test('When done: a countdown that can be cancelled; then sleep happens when all is finished', async () => {
  const { page } = app;
  await page.evaluate(() => { window.__countdown = 3; });
  await page.click('#btnWhenDone');
  await page.check('#wd-shutdown');
  await page.getByRole('button', { name: 'OK', exact: true }).click();
  await expect(page.locator('#btnWhenDone')).toHaveText('Then shut down');
  await addLink(page, `${SITE}/file/300000/last1.bin`);
  await expect(page.locator('#cdNum')).toBeVisible({ timeout: 30000 });
  await expect(page.locator('#dlgTitle')).toHaveText('All downloads are finished');
  await sleep(1500); // several screen updates come meanwhile: still only one countdown
  await page.screenshot({ path: path.join(OUT, '29-when-done.png') });
  await page.getByRole('button', { name: 'Cancel' }).click();
  await expect(page.locator('#btnWhenDone')).toHaveText('');
  await sleep(3500);
  expect(await (await fetch(`http://127.0.0.1:${UI}/power`)).json()).toEqual(null);
  // Now sleep, and let the minute (here 3 s) run out.
  await page.click('#btnWhenDone');
  await page.check('#wd-sleep');
  await page.getByRole('button', { name: 'OK', exact: true }).click();
  await addLink(page, `${SITE}/file/300001/last2.bin`);
  await expect.poll(async () => (await fetch(`http://127.0.0.1:${UI}/power`)).json(), { timeout: 30000 }).toEqual(['sleep']);
  await expect(page.locator('#btnWhenDone')).toHaveText('');
});

test('Clipboard watcher: a copied download link shows a quiet bar; Download adds it', async () => {
  const { page } = app;
  const clip = (t) => fetch(`http://127.0.0.1:${UI}/clip`, { method: 'POST', body: t });
  await clip('something copied before');
  await setSettings(page, { watchClipboard: true });
  await sleep(1500);
  await clip('just words, not a link');
  await sleep(1500);
  await expect(page.locator('#clipBar')).toBeHidden();
  await clip(`${SITE}/file/123456/copied.zip`);
  await expect(page.locator('#clipBar')).toBeVisible({ timeout: 5000 });
  await expect(page.locator('#clipText')).toHaveText('You copied a download link: copied.zip');
  await expect(page.locator('#veil')).toBeHidden(); // nothing popped up
  await page.screenshot({ path: path.join(OUT, '30-clipboard-bar.png') });
  await page.click('#clipGo');
  await expect(page.locator('#clipBar')).toBeHidden();
  await expect(row(page, 'copied.zip').locator('.qs.done')).toBeVisible({ timeout: 30000 });
  // "No thanks" just hides it.
  await clip(`${SITE}/file/1000/other.zip`);
  await expect(page.locator('#clipBar')).toBeVisible({ timeout: 5000 });
  await page.click('#clipNo');
  await expect(page.locator('#clipBar')).toBeHidden();
  await expect(row(page, 'other.zip')).toHaveCount(0);
  await setSettings(page, { watchClipboard: false });
});

test('Batch list: a range makes many links with a preview; a link already in the list is asked about', async () => {
  const { page } = app;
  await page.click('#btnAdd');
  const ta = page.locator('#dlgBody textarea');
  await ta.fill(`${SITE}/file/3000/batch[01-03].bin`);
  await expect(page.locator('#batchInfo')).toContainText('This makes 3 links');
  await expect(page.locator('#batchInfo')).toContainText('batch01.bin');
  await expect(page.locator('#batchInfo')).toContainText('batch03.bin');
  await page.screenshot({ path: path.join(OUT, '31-batch-preview.png') });
  await ta.fill(`${SITE}/file/3000/f[1-99999].bin`);
  await expect(page.locator('#batchInfo')).toContainText('more than 5000 links');
  await ta.fill(`${SITE}/file/3000/batch[01-03].bin`);
  await page.locator('#dlgBtns button', { hasText: 'Download' }).click();
  for (const n of ['batch01.bin', 'batch02.bin', 'batch03.bin']) {
    await expect(row(page, n).locator('.qs.done')).toBeVisible({ timeout: 30000 });
  }
  await sleep(1500);
  await expect(page.locator('#setDone')).not.toContainText('batch'); // "run setup.exe" is only for a game's parts
  await expect(page.locator('#veil')).toBeHidden();

  // One link already in the list: "Show it" picks it in the list.
  await page.click('#btnAdd');
  await page.locator('#dlgBody textarea').fill(`${SITE}/file/3000/batch02.bin`);
  await page.locator('#dlgBtns button', { hasText: 'Download' }).click();
  await expect(page.locator('#dlgTitle')).toHaveText('Already in your list');
  await expect(page.locator('#dlgBody')).toContainText('"batch02.bin" is already in your list (finished).');
  await page.screenshot({ path: path.join(OUT, '32-already-in-list.png') });
  await page.locator('#dlgBtns button', { hasText: 'Show it' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  await expect(row(page, 'batch02.bin')).toHaveClass(/sel/);
  await expect(row(page, 'batch02.bin')).toHaveCount(1);

  // Several, some already there: "Skip those" adds only the new one.
  await page.click('#btnAdd');
  await page.locator('#dlgBody textarea').fill(`${SITE}/file/3000/batch[01-04].bin`);
  await page.locator('#dlgBtns button', { hasText: 'Download' }).click();
  await expect(page.locator('#dlgBody')).toContainText('3 of these links are already in your list.');
  await page.locator('#dlgBtns button', { hasText: 'Skip those' }).click();
  await expect(row(page, 'batch04.bin').locator('.qs.done')).toBeVisible({ timeout: 30000 });
  await expect(row(page, 'batch01.bin')).toHaveCount(1);
});

test('Settings: "keep running next to the clock" is ON at first and is kept when switched off', async () => {
  const { page } = app;
  await page.click('#btnSettings');
  await expect(page.locator('#setTray')).toBeChecked();
  await page.uncheck('#setTray');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  let st = JSON.parse(fs.readFileSync(path.join(work, 'data', 'settings.json'), 'utf8'));
  expect(st.quitOnClose).toBe(true);
  await page.click('#btnSettings');
  await expect(page.locator('#setTray')).not.toBeChecked();
  await page.check('#setTray');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  st = JSON.parse(fs.readFileSync(path.join(work, 'data', 'settings.json'), 'utf8'));
  expect(st.quitOnClose || false).toBe(false);
});

test('Grabbed: remember the choices for a site, watch a page for changes, search everything grabbed', async () => {
  const { page } = app;
  await fetch(`${SITE}/news-set?v=1`);
  await openGrabFor(page, `${SITE}/news`);
  await expect(page.locator('#gTitle')).toHaveText('Tea news', { timeout: 30000 });
  // Choices for this site: Markdown only, kept for the next page of the site.
  await page.locator('#gfDocx').uncheck();
  await page.locator('#gfMd').check();
  await expect(page.locator('#gfRecipe')).not.toBeChecked();
  await page.locator('#gfRecipe').check();
  // Watch it: nothing pops up, the button says so.
  await page.click('#gWatch');
  await expect(page.locator('#gWatch')).toHaveText('Watched');
  await expect(page.locator('#gWatch')).toBeDisabled();
  await page.fill('#gFolder', path.join(work, 'Grabbed', 'News'));
  await page.click('#gSave');
  await expect(page.locator('#gResult')).toBeVisible({ timeout: 60000 });
  expect(fs.existsSync(path.join(work, 'Grabbed', 'News', 'Tea news.md'))).toBe(true);
  await page.click('#gDone');
  await expect(page.locator('#gveil')).toBeHidden();

  // The next page of the same site starts with those choices.
  await openGrabFor(page, `${SITE}/article`);
  await expect(page.locator('#gTitle')).toHaveText('Coffee Growing Guide', { timeout: 30000 });
  await expect(page.locator('#gNote')).toContainText('Using your choices for 127.0.0.1');
  await expect(page.locator('#gfMd')).toBeChecked();
  await expect(page.locator('#gfDocx')).not.toBeChecked();
  await expect(page.locator('#gfRecipe')).toBeChecked();
  await expect(page.locator('#gFolder')).toHaveValue(path.join(work, 'Grabbed', 'Coffee Growing Guide - 127.0.0.1'));
  await page.click('#gClose');
  await expect(page.locator('#gveil')).toBeHidden();

  // Search: words from everything grabbed and saved.
  await more(page, '#btnGrabbed');
  await expect(page.locator('#dlgTitle')).toHaveText('Saved pages');
  await expect(page.locator('#gsResults')).toContainText('Tea news');
  await expect(page.locator('#gsResults')).toContainText('Coffee Growing Guide');
  await page.fill('#gsQuery', 'harvest MARCH');
  await expect(page.locator('#gsResults')).toContainText('1 page found');
  await expect(page.locator('#gsResults .gsr')).toHaveCount(1);
  await expect(page.locator('#gsResults mark').first()).toHaveText(/harvest/i);
  await page.screenshot({ path: path.join(OUT, '33-grabbed-search.png') });
  await page.locator('#gsResults button', { hasText: 'Open page' }).click();
  await expect.poll(async () => (await (await fetch(`http://127.0.0.1:${UI}/opened`)).json())).toEqual([`${SITE}/news`]);
  await page.fill('#gsQuery', 'nothing-like-this');
  await expect(page.locator('#gsResults')).toContainText('No saved page has all of these words.');

  // The page changes; "Look now" finds what is new; a quiet mark on the button.
  await fetch(`${SITE}/news-set?v=2`);
  await page.click('#gr-watched');
  const w = page.locator('#wpList .wprow').first();
  await expect(w).toContainText('No change since you added it');
  expect(await w.evaluate((e) => getComputedStyle(e).display)).toBe('block'); // not squashed into one line by the player list's look
  await w.locator('button', { hasText: 'Look now' }).click();
  await expect(page.locator('#wpList .wprow.unseen')).toHaveCount(1, { timeout: 30000 });
  await expect(page.locator('#gr-watched')).toHaveText('Watched pages (1 changed)');
  await expect(page.locator('#grabbedBadge')).toHaveText('1');
  await page.locator('#wpList .wprow button', { hasText: 'What changed' }).click();
  const diff = page.locator('#wpList .grdiff');
  await expect(diff.locator('.add')).toHaveText(['+ Green tea harvest starts in April.', '+ New: white tea from Yunnan.']);
  await expect(diff.locator('.gone')).toHaveText(['− Green tea harvest starts in March.']);
  await page.screenshot({ path: path.join(OUT, '34-watched-changed.png') });
  await expect(page.locator('#grabbedBadge')).toBeHidden();

  // Site choices: listed, and can be forgotten.
  await page.click('#gr-recipes');
  await expect(page.locator('#rList')).toContainText('127.0.0.1');
  await expect(page.locator('#rList')).toContainText('Text as Markdown');
  await page.locator('#rList button', { hasText: 'Forget' }).click();
  await expect(page.locator('#rList .grrow')).toHaveCount(0);
  await page.click('#gr-watched');
  await page.locator('#wpList button', { hasText: 'Stop watching' }).click();
  await expect(page.locator('#wpList .wprow')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
});

test('Send to phone: a QR code and a link on the home network give the finished file', async () => {
  const { page } = app;
  await addLink(page, `${SITE}/file/40000/for-phone.bin`);
  await expect(row(page, 'for-phone.bin').locator('.qs.done')).toBeVisible({ timeout: 30000 });
  await row(page, 'for-phone.bin').click();
  await page.locator('#dActions button', { hasText: 'Send to phone' }).click();
  await expect(page.locator('#dlgTitle')).toHaveText('Send to phone');
  await expect(page.locator('#phoneQR')).toBeVisible();
  expect(await page.locator('#phoneQR').evaluate((i) => i.naturalWidth)).toBeGreaterThan(200);
  const link = (await page.locator('#phoneLink').textContent()).trim();
  expect(link).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/p\/[0-9a-f]{32}\/for-phone\.bin$/);
  await page.screenshot({ path: path.join(OUT, '35-send-to-phone.png') });
  const got = Buffer.from(await (await fetch(link)).arrayBuffer());
  expect(crypto.createHash('sha256').update(got).digest('hex')).toBe(await siteSha(40000));
  await page.locator('#dlgBtns button', { hasText: 'Stop sharing' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  expect((await fetch(link)).status).toBe(404);
});

test('Live stream: recorded from now until Stop recording, then saved as a video with picture and sound', async () => {
  const { page } = app;
  await fetch(`${SITE}/video/live-reset`);
  await openVideoFor(page, `${SITE}/video/live/Tea-Garden-Live.m3u8`);
  await expect(page.locator('#vLive')).toHaveText('LIVE NOW', { timeout: 60000 });
  await expect(page.locator('#dlgTitle')).toHaveText('Record a live stream');
  await page.screenshot({ path: path.join(OUT, '36-live-box.png') });
  await page.click('#vRecord');
  await expect(page.locator('#veil')).toBeHidden();
  const r = row(page, 'Tea-Garden-Live');
  await expect(r).toHaveCount(1);
  await r.click();
  await expect(page.locator('#dActions button', { hasText: 'Stop recording' })).toBeVisible({ timeout: 30000 });
  await expect(page.locator('#dActions button', { hasText: 'Pause' })).toHaveCount(0);
  await expect(page.locator('#limitBtn')).toHaveCount(0); // ffmpeg records at the stream's own speed
  await expect(page.locator('#detail')).not.toContainText('does not allow resuming');
  await expect(page.locator('#detail')).not.toContainText(/(bytes|KB|MB) of /); // no end size for a live stream
  await expect(page.locator('#detail')).toContainText(/Recording live · 0:0[3-9]/, { timeout: 30000 });
  await page.screenshot({ path: path.join(OUT, '37-live-recording.png') });
  await page.locator('#dActions button', { hasText: 'Stop recording' }).click();
  await expect(r.locator('.qs.done')).toBeVisible({ timeout: 60000 });
  const files = fs.readdirSync(path.join(work, 'dl', 'Videos')).filter((f) => f.startsWith('Tea-Garden-Live') && f.endsWith('.mp4'));
  expect(files.length).toBe(1);
  const info = streamsOf(path.join(work, 'dl', 'Videos', files[0]));
  expect(info.kinds).toBe('Video+Audio');
  expect(info.secs).toBeGreaterThan(2);
  expect(fs.readdirSync(path.join(work, 'dl', 'Videos')).filter((f) => f.includes('.sgpart'))).toEqual([]);
});

test('Live stream: "Stop by itself after" ends the recording without a click', async () => {
  const { page } = app;
  await fetch(`${SITE}/video/live-reset`);
  await openVideoFor(page, `${SITE}/video/live/Tea-Garden-Live.m3u8`);
  // Recorded before: asked first, then recorded again.
  await expect(page.locator('#dlgTitle')).toHaveText('Already in your list');
  await page.locator('#dlgBtns button', { hasText: 'Download again' }).click();
  await expect(page.locator('#vLive')).toBeVisible({ timeout: 60000 });
  await page.fill('#vMinutes', '0.5');
  await page.click('#vRecord');
  await expect(page.locator('#dlgErr')).toContainText('whole minutes');
  await page.fill('#vMinutes', '1');
  await page.fill('#vFolder', path.join(work, 'dl', 'Live'));
  await page.click('#vRecord');
  await expect(page.locator('#veil')).toBeHidden();
  // The harness makes "a minute" 4 seconds long (SWIFTGET_MINUTE).
  await expect(row(page, 'Tea-Garden-Live').locator('.qs.done')).toHaveCount(2, { timeout: 60000 });
  const files = fs.readdirSync(path.join(work, 'dl', 'Live')).filter((f) => f.endsWith('.mp4'));
  expect(files.length).toBe(1);
});

test('Search: YouTube-style videos, the Internet Archive and a qBittorrent plugin; results open the right box', async () => {
  const { page } = app;
  await more(page, '#btnSearch');
  await expect(page.locator('#dlgTitle')).toHaveText('Search');
  // Add the plugin first (a broken one is refused in plain words).
  await page.click('#sr-places');
  await expect(page.locator('#plList .plrow')).toHaveCount(2);
  await page.fill('#plLink', `${SITE}/plugins/broken.py`);
  await page.click('#plAdd');
  await expect(page.locator('#dlgErr')).toContainText('no search plugin');
  await page.fill('#plLink', `${SITE}/plugins/teatracker.py`);
  await page.click('#plAdd');
  await expect(page.locator('#plList .plrow')).toHaveCount(3, { timeout: 30000 });
  await expect(page.locator('#plList')).toContainText('Tea Tracker 1.0');
  await page.screenshot({ path: path.join(OUT, '38-search-places.png') });
  await page.click('#sr-results');
  await page.fill('#srQuery', 'tea');
  await page.click('#srGo');
  // 3 videos + 3 from the Archive (2 films, 1 music) + 2 from the plugin
  await expect(page.locator('#srResults .srrow')).toHaveCount(8, { timeout: 60000 });
  await expect(page.locator('#srStatus')).toHaveText('', { timeout: 60000 });
  await expect(page.locator('#srBar .chip')).toHaveText(['All 8', 'Videos 3', 'Torrents 5']);
  await expect(page.locator('#srResults')).toContainText('Internet Archive');
  await expect(page.locator('#srResults')).toContainText('42 sharing');
  await page.screenshot({ path: path.join(OUT, '39-search-results.png') });
  await page.selectOption('#srSort', 'seeds');
  await expect(page.locator('#srResults .srrow').first()).toContainText('Tea Quest');
  await page.locator('#srBar .chip', { hasText: 'Videos' }).click();
  await expect(page.locator('#srResults .srrow')).toHaveCount(3);
  // A video opens the video box.
  await page.locator('#srResults .srrow', { hasText: 'Oolong' }).getByRole('button', { name: 'Download' }).click();
  await expect(page.locator('#dlgTitle')).toHaveText('Download a video');
  await expect(page.locator('#vTitle')).toHaveText(/Oolong/, { timeout: 60000 });
  await page.keyboard.press('Escape');
  // The results are still there; a plugin link that is not a .torrent goes through the plugin.
  await more(page, '#btnSearch');
  await page.locator('#srBar .chip', { hasText: 'Torrents' }).click();
  await page.locator('#srResults .srrow', { hasText: 'Tea Film 1080p' }).getByRole('button', { name: 'Download' }).click();
  await expect(page.locator('#tName')).toHaveText('Tea Film.mkv', { timeout: 30000 });
  await page.keyboard.press('Escape');
  // An Archive item opens its torrent.
  await more(page, '#btnSearch');
  await page.selectOption('#srCat', 'movies');
  await page.click('#srGo');
  await expect(page.locator('#srStatus')).toHaveText('', { timeout: 60000 });
  await page.locator('#srResults .srrow', { hasText: 'Tea Show tapes' }).getByRole('button', { name: 'Download' }).click();
  await expect(page.locator('#tName')).toHaveText('Tea Show', { timeout: 30000 });
  await page.keyboard.press('Escape');
  // Switching a place off is kept; nothing to search shows plain words.
  await more(page, '#btnSearch');
  await page.click('#sr-places');
  for (const n of ['YouTube', 'Internet Archive', 'Tea Tracker']) await page.getByRole('checkbox', { name: 'Search on ' + n }).uncheck();
  await page.click('#sr-results');
  await page.click('#srGo');
  await expect(page.locator('#dlgErr')).toContainText('switched off');
  await page.click('#sr-places');
  for (const n of ['YouTube', 'Internet Archive']) await page.getByRole('checkbox', { name: 'Search on ' + n }).check();
  await page.locator('#plList .plrow', { hasText: 'Tea Tracker' }).getByRole('button', { name: 'Remove' }).click();
  await expect(page.locator('#plList .plrow')).toHaveCount(2);
  await page.keyboard.press('Escape');
});

test('Groups: a batch list is one row with one progress bar; it opens, pauses, renames; kinds on the left filter the list', async () => {
  const { page } = app;
  await page.evaluate(() => localStorage.removeItem('groupsOpenAll')); // the way a person sees it: groups folded
  await page.click('#btnAdd');
  await page.locator('#dlgBody textarea').fill(`${SITE}/file/1500000/grp[1-4].bin?rate=150000`);
  await page.locator('#dlgBtns button', { hasText: 'Download' }).click();
  const g = page.locator('.qi.grp', { hasText: 'grp[1-4].bin' });
  await expect(g).toHaveCount(1);
  await expect(g).toContainText('4 files');
  await expect(row(page, 'grp1.bin')).toBeHidden(); // folded: the list is not crowded
  await g.click();
  await expect(page.locator('#dName')).toHaveText('grp[1-4].bin');
  await expect(page.locator('#dMeta')).toContainText('of 4 files done');
  await page.screenshot({ path: path.join(OUT, '40-group.png') });
  await page.locator('#dActions').getByRole('button', { name: 'Pause all' }).click();
  await expect(g.locator('.qs')).toHaveText('Paused', { timeout: 15000 });
  await g.click(); // a second click shows the files
  await expect(g).toHaveAttribute('aria-expanded', 'true');
  for (const n of ['grp1.bin', 'grp4.bin']) await expect(row(page, n)).toBeVisible();
  await expect(row(page, 'grp2.bin')).toHaveClass(/child/);
  await page.click('#gShow');
  await expect(row(page, 'grp1.bin')).toBeHidden();
  // Rename, then resume all and let it finish.
  await page.locator('#dActions').getByRole('button', { name: 'Rename' }).click();
  await page.fill('#grpName', 'Four parts');
  await page.locator('#dlgBtns button', { hasText: 'Rename' }).click();
  const g2 = page.locator('.qi.grp', { hasText: 'Four parts' });
  await expect(g2).toHaveCount(1);
  await expect(page.locator('#dName')).toHaveText('Four parts');
  await page.locator('#dActions').getByRole('button', { name: 'Resume all' }).click();
  await expect(g2.locator('.qs')).toHaveText('All 4 done', { timeout: 60000 });
  // Kinds on the left.
  await expect(page.locator('#kinds .kind[data-k="groups"] b')).not.toHaveText('');
  await page.click('#kinds .kind[data-k="Videos"]');
  await expect(g2).toBeHidden();
  await expect(page.locator('.qi:not([hidden])', { hasText: '.mp4' }).first()).toBeVisible();
  await page.screenshot({ path: path.join(OUT, '41-kinds-videos.png') });
  await page.click('#kinds .kind[data-k="groups"]');
  await expect(g2).toBeVisible();
  await expect(page.locator('.qi:not([hidden])', { hasText: 'later.bin' })).toHaveCount(0);
  await page.click('#kinds .kind[data-k="all"]');
  await expect(page.locator('.qi:not([hidden])', { hasText: 'later.bin' }).first()).toBeVisible();
  // Settings in pages.
  await page.click('#btnSettings');
  await expect(page.locator('#sp-general')).toHaveAttribute('aria-current', 'page');
  await expect(page.locator('#setDir')).toBeVisible();
  await expect(page.locator('#setLimit')).toBeHidden();
  await page.click('#sp-speed');
  await expect(page.locator('#setLimit')).toBeVisible();
  await expect(page.locator('#setDir')).toBeHidden();
  await page.click('#sp-torrents');
  await expect(page.locator('#dlgBody')).toContainText('shares back once');
  await page.screenshot({ path: path.join(OUT, '42-settings-pages.png') });
  await page.getByRole('button', { name: 'Cancel' }).click();
  await page.evaluate(() => localStorage.setItem('groupsOpenAll', '1'));
});

test('Right-click menu, drag to reorder, History, site options and folder rules, unpack by itself, backup', async () => {
  const { page } = app;
  // Settings: unpack by itself, a site's own connections, a folder rule.
  await page.click('#btnSettings');
  await page.check('#setUnzip');
  await page.click('#sp-sites');
  await page.click('#setAddSite');
  await page.locator('#setSites .rsite').last().fill('127.0.0.1');
  await page.locator('#setSites .rconns').last().fill('2');
  await page.click('#setAddRule');
  await page.locator('#setRules .rwords').last().fill('invoice');
  await page.locator('#setRules .rfolder').last().fill('Invoices'); // not a full path: refused
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#dlgErr')).toContainText('full path');
  await page.locator('#setRules .rfolder').last().fill(path.join(work, 'dl', 'Invoices'));
  for (const s of ['#setSites .rsite', '#setRules .rwords']) { // each box wide enough to type in
    expect((await page.locator(s).last().boundingBox()).width).toBeGreaterThan(100);
  }
  await page.screenshot({ path: path.join(OUT, '43-settings-sites.png') });
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  const st = JSON.parse(fs.readFileSync(path.join(work, 'data', 'settings.json'), 'utf8'));
  expect(st.sites).toEqual([{ host: '127.0.0.1', connections: 2, folder: '' }]);
  expect(st.unzip).toBe(true);

  await addLink(page, `${SITE}/file/50000/invoice-may.bin`);
  await expect(row(page, 'invoice-may.bin').locator('.qs.done')).toBeVisible({ timeout: 30000 });
  expect(fs.existsSync(path.join(work, 'dl', 'Invoices', 'invoice-may.bin'))).toBe(true);
  await addLink(page, `${SITE}/zip/Tea-Pack.zip`);
  await expect(row(page, 'Tea-Pack.zip').locator('.qs.done')).toBeVisible({ timeout: 30000 });
  await row(page, 'Tea-Pack.zip').click();
  await expect(page.locator('#openUnpacked')).toBeVisible({ timeout: 15000 });
  await expect(page.locator('#dInfo')).toContainText('Unpacked to');
  expect(fs.readFileSync(path.join(work, 'dl', 'Compressed', 'Tea-Pack', 'Tea Pack', 'recipes', 'chai.txt'), 'utf8')).toBe('Milk, tea, spice.');

  // Right-click menu.
  await row(page, 'invoice-may.bin').click({ button: 'right' });
  const menu = page.locator('#ctxMenu');
  await expect(menu).toBeVisible();
  await expect(menu).toContainText('Open file');
  await expect(menu).toContainText('Download again');
  await page.screenshot({ path: path.join(OUT, '44-right-click.png') });
  await menu.locator('.mi', { hasText: 'Copy link' }).click();
  await expect(menu).toBeHidden();
  expect(await (await fetch(`http://127.0.0.1:${UI}/copied`)).text()).toBe(`${SITE}/file/50000/invoice-may.bin`);
  await row(page, 'invoice-may.bin').click({ button: 'right' });
  await page.keyboard.press('Escape');
  await expect(menu).toBeHidden();
  await expect(page.locator('#veil')).toBeHidden();
  for (const n of ['invoice-may.bin', 'Tea-Pack.zip']) {
    await row(page, n).click({ button: 'right' });
    await menu.locator('.mi', { hasText: 'Move to a group' }).click();
    await page.fill('#moveGroup', 'Paperwork');
    await page.locator('#dlgBtns button', { hasText: 'Move' }).click();
    await expect(page.locator('#veil')).toBeHidden();
  }
  const grp = page.locator('.qi.grp', { hasText: 'Paperwork' });
  await expect(grp).toContainText('2 files');

  // Drag the group below another download: lower in the list starts sooner.
  // (a row close by, so nothing has to scroll while dragging)
  const target = await page.evaluate(() => {
    const rs = [...document.querySelectorAll('#qlist .qi:not([hidden])')];
    const g = rs.findIndex((r) => r.dataset.set === 'Paperwork');
    // a plain download (not in a group) a little further down
    return rs.slice(g + 4).find((r) => r.dataset.id && !r.classList.contains('child') && !r.dataset.set).dataset.id;
  });
  await grp.dragTo(page.locator(`#qlist .qi[data-id="${target}"]`)); // a real mouse drag
  await expect.poll(() => page.evaluate((t) => {
    const rs = [...document.querySelectorAll('#qlist .qi:not([hidden])')];
    return rs.findIndex((r) => r.dataset.id === t) - rs.findIndex((r) => r.dataset.set === 'Paperwork');
  }, target)).toBe(3); // now right above it: the group, its 2 files, then it

  // History: finished downloads, even after they leave the list.
  await page.click('#kHistory');
  await page.fill('#hQuery', 'invoice may');
  await expect(page.locator('#hList .hrow')).toHaveCount(1);
  await expect(page.locator('#hList')).toContainText('invoice-may.bin');
  await page.screenshot({ path: path.join(OUT, '45-history.png') });
  await page.locator('#hList .hrow').getByRole('button', { name: 'Download again' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  await expect(page.locator('.qi', { hasText: 'invoice-may' })).toHaveCount(2, { timeout: 15000 });

  // Backup: one file with the settings and the list.
  const bfile = path.join(work, 'backup.json');
  const msg = await page.evaluate((p) => window.go.bridge.App.BackupTo(p), bfile);
  expect(msg).toContain('downloads');
  const b = JSON.parse(fs.readFileSync(bfile, 'utf8'));
  expect(b.settings.rules[0].contains).toBe('invoice');
  expect(b.downloads.length).toBeGreaterThan(10);
  await page.click('#btnSettings');
  await page.click('#sp-backup');
  await expect(page.locator('#setBackup')).toBeVisible();
  await expect(page.locator('#setRestore')).toBeVisible();
  await page.getByRole('button', { name: 'Cancel' }).click();
});

test('Type icons, pictures of finished videos, waiting during full screen, the speed meter, the done message', async () => {
  const { page } = app;
  const ui = (p) => fetch(`http://127.0.0.1:${UI}${p}`);
  await page.click('#kinds .kind[data-k="all"]');
  // An icon for each kind of file.
  await expect(page.locator('#qlist .qi .ic svg').first()).toBeVisible();
  expect(await page.locator('#qlist .qi .ic.k-Videos').count()).toBeGreaterThan(0);
  expect(await page.locator('#qlist .qi.grp .ic.k-group').count()).toBeGreaterThan(0);

  // A finished video shows a picture of itself instead of its parts.
  await page.click('#kinds .kind[data-k="Videos"]');
  await page.locator('#qlist .qi:not([hidden]):not(.grp)', { hasText: '.mp4' }).first().click();
  const thumb = page.locator('#dThumb');
  await expect(thumb).toBeVisible({ timeout: 20000 });
  await expect.poll(() => thumb.evaluate((i) => i.naturalWidth)).toBeGreaterThan(100);
  await expect(page.locator('#dMap')).toBeHidden();
  // The picture keeps its shape (the user saw a video picture stretched sideways).
  const shape = await thumb.evaluate((i) => [i.naturalWidth / i.naturalHeight, i.clientWidth / i.clientHeight]);
  expect(Math.abs(shape[0] - shape[1])).toBeLessThan(0.03);
  await page.screenshot({ path: path.join(OUT, '46-thumbnail.png') });
  await page.click('#kinds .kind[data-k="Pictures"]');
  const pic = page.locator('#qlist .qi:not([hidden]):not(.grp)').first();
  if (await pic.count()) {
    await pic.click();
    await expect(thumb).toBeVisible({ timeout: 20000 });
  }
  await page.click('#kinds .kind[data-k="all"]');

  // Settings: "Games and desktop".
  await page.click('#btnSettings');
  await page.click('#sp-desktop');
  await expect(page.locator('#setFull')).toBeChecked();
  await expect(page.locator('#setMeter')).not.toBeChecked(); // off at first (user request: not on every screen)
  await expect(page.locator('#setDoneMsg')).not.toBeChecked(); // off at first
  await page.check('#setMeter');
  await page.check('#setDoneMsg');
  await page.screenshot({ path: path.join(OUT, '47-settings-desktop.png') });
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();

  // A full-screen game starts: the download waits, and goes on after.
  await addLink(page, `${SITE}/file/${3 << 20}/during-game.bin?rate=262144`);
  const r = row(page, 'during-game.bin');
  await expect(r).toBeVisible();
  await expect.poll(async () => (await (await ui('/meter')).json())?.[0], { timeout: 10000 }).toBe(true); // the meter shows
  await ui('/fullscreen?on=1');
  await expect(r.locator('.qs')).toHaveText('Waiting', { timeout: 10000 });
  await expect(page.locator('#bigLab')).toContainText('full-screen');
  await r.click();
  await expect(page.locator('#dBanners')).toContainText('full-screen');
  await expect(page.locator('#dMeta')).toContainText('full-screen');
  await page.screenshot({ path: path.join(OUT, '48-full-screen-wait.png') });
  await expect.poll(async () => (await (await ui('/meter')).json())?.[0]).toBe(false); // nothing running: hidden
  await ui('/fullscreen?on=0');
  await expect(r.locator('.qs')).toHaveClass(/done/, { timeout: 60000 });
  // The done message (switched on above).
  await expect.poll(async () => JSON.stringify(await (await ui('/notified')).json()), { timeout: 10000 }).toContain('Downloaded: during-game.bin');
});

test('No speed modes, passwords for packed files, a sound and "Open when done", the Grab and Phone pages', async () => {
  const { page } = app;
  const ui = (p) => fetch(`http://127.0.0.1:${UI}${p}`);
  const said = async () => JSON.stringify(await (await ui('/notified')).json());
  // Speed modes were taken out (the user sets a limit himself); one left on from before goes back to full speed.
  await expect(page.locator('#modes')).toHaveCount(0);
  await page.evaluate(() => window.go.bridge.App.SetSpeedMode('slow'));
  await page.reload();
  await expect.poll(async () => (await page.evaluate(() => window.go.bridge.App.Snapshot())).speedMode, { timeout: 8000 }).toBe('');

  // Passwords and the sound are kept.
  await page.click('#btnSettings');
  await page.fill('#setPasswords', 'www.example.org\n\n  fitgirl  ');
  await page.click('#sp-desktop');
  await page.check('#setDoneSound');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  await page.click('#btnSettings');
  await expect(page.locator('#setPasswords')).toHaveValue('www.example.org\nfitgirl');
  await page.getByRole('button', { name: 'Cancel' }).click();

  // "Open when done" from the right-click menu; the sound when it is done.
  await addLink(page, `${SITE}/file/${1 << 20}/open-me.bin?rate=262144`);
  const r = row(page, 'open-me.bin');
  await expect(r).toBeVisible();
  await r.click({ button: 'right' });
  await page.locator('#ctxMenu .mi', { hasText: 'Open when done' }).click();
  await r.click({ button: 'right' });
  await expect(page.locator('#ctxMenu .mi', { hasText: '✓ Open when done' })).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(r.locator('.qs')).toHaveClass(/done/, { timeout: 60000 });
  await expect.poll(said, { timeout: 10000 }).toContain('(opened) open-me.bin');
  expect(await said()).toContain('(sound)');

  // Grab: the sites whose choices are remembered, with Forget.
  await page.evaluate(() => window.go.bridge.App.SaveRecipe({ host: 'tea.example', kinds: ['image'], text: true, formats: ['docx'], tables: true, tableFormats: ['xlsx'] }));
  await page.click('#btnSettings');
  await page.click('#sp-grab');
  const recs = page.locator('#setRecipes .rrec');
  await expect(recs.first()).toBeVisible();
  const n = await recs.count();
  await page.screenshot({ path: path.join(OUT, '50-settings-grab.png') });
  await recs.first().getByRole('button', { name: 'Forget' }).click();
  await expect(recs).toHaveCount(n - 1);
  // Phone: how long a link works, what is shared now.
  await page.click('#sp-phone');
  await page.selectOption('#setPhoneMin', '60');
  await page.screenshot({ path: path.join(OUT, '51-settings-phone.png') });
  const stop = page.locator('#setShares button', { hasText: 'Stop sharing all' });
  if (await stop.count()) {
    await stop.click();
    await expect(page.locator('#setShares')).toContainText('Nothing is shared now');
  }
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  await page.click('#btnSettings');
  await page.click('#sp-phone');
  await expect(page.locator('#setPhoneMin')).toHaveValue('60');
  await page.getByRole('button', { name: 'Cancel' }).click();
});

test('Check links before downloading, and a watch folder for .torrent files', async () => {
  const { page } = app;
  // Check links: one works, one does not; leave out the bad one.
  await page.click('#btnAdd');
  const ta = page.locator('#dlgBody textarea');
  await ta.fill(`${SITE}/file/40960/checked.bin` + '\n' + `${SITE}/no-such-file-here.bin`);
  await page.click('#addCheck');
  const list = page.locator('#checkList');
  await expect(list).toBeVisible();
  await expect(list.locator('.cksum')).toContainText('1 of 2 links work');
  await expect(list.locator('.ck.ok')).toContainText('40 KB');
  await expect(list.locator('.ck.bad')).toHaveCount(1);
  await page.screenshot({ path: path.join(OUT, '52-check-links.png') });
  await page.click('#checkPrune');
  await expect(ta).toHaveValue(`${SITE}/file/40960/checked.bin`);
  await page.getByRole('button', { name: 'Cancel' }).click();

  // Watch folder: a broken .torrent is moved to "Could not add" with a note saying why.
  const wf = path.join(OUT, 'watch-folder');
  fs.rmSync(wf, { recursive: true, force: true });
  fs.mkdirSync(wf, { recursive: true });
  await page.click('#btnSettings');
  await page.click('#sp-torrents');
  await page.fill('#setWatchFolder', wf);
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  fs.writeFileSync(path.join(wf, 'broken.torrent'), 'this is not a torrent');
  const bad = path.join(wf, 'Could not add');
  await expect.poll(() => fs.existsSync(path.join(bad, 'broken.torrent')), { timeout: 15000 }).toBe(true);
  expect(fs.readdirSync(bad).some((f) => f.endsWith('.txt'))).toBe(true);
  expect(fs.existsSync(path.join(wf, 'broken.torrent'))).toBe(false);
  await page.click('#btnSettings');
  await page.click('#sp-torrents');
  await expect(page.locator('#setWatchFolder')).toHaveValue(wf);
  await page.fill('#setWatchFolder', '');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
});

test('Welcome guide on the first start, Updates in Settings', async () => {
  const { page } = app;
  const ui = (p) => fetch(`http://127.0.0.1:${UI}${p}`);
  // A first start: the guide shows by itself.
  await page.evaluate(async () => { const s = await window.go.bridge.App.GetSettings(); await window.go.bridge.App.SaveSettings({ ...s, welcomed: false }); });
  await page.reload();
  await expect(page.locator('#dlgTitle')).toHaveText('Getting started');
  await expect(page.locator('#dlgBody')).toContainText('Welcome to SwiftGet');
  await expect(page.locator('#wDir')).toContainText(path.join(work, 'dl'));
  await expect(page.locator('#wBack')).toBeHidden();
  await page.screenshot({ path: path.join(OUT, '53-welcome-1.png') });
  // (No door for Chrome in this test: say there is one, with nothing connected yet.)
  let live = { connected: false, version: '' };
  await page.route('**/api/ExtensionInfo', (r) => r.fulfill({ json: { result: { ready: true, port: 1, error: '', folder: path.join(ROOT, 'extension'), newest: '0.8.0', old: false, ...live } } }));
  await page.click('#wNext');
  await expect(page.locator('#dlgBody')).toContainText('Load unpacked');
  await expect(page.locator('#extLive')).toContainText('Not connected yet');
  await expect(page.locator('#dlgBody')).toContainText(path.join(ROOT, 'extension'));
  for (const [w, h] of [[900, 600], [1180, 760]]) {
    await page.setViewportSize({ width: w, height: h });
    expect(await page.evaluate(spills), `adding to Chrome at ${w}x${h}`).toEqual([]);
    await page.screenshot({ path: path.join(OUT, `54-welcome-2-${w}.png`) });
  }
  // "Copy the folder's address" and "Copy the address and open Chrome" put the right words on the clipboard.
  await page.click('#wCopyFolder');
  await expect.poll(async () => (await ui('/copied')).text()).toContain('extension');
  await page.click('#wOpenExt');
  await expect.poll(async () => JSON.stringify(await (await ui('/opened')).json())).toContain('(folder) ');
  await page.click('#wCopyExt');
  await expect.poll(async () => (await ui('/copied')).text()).toContain('chrome://extensions');
  await expect.poll(async () => JSON.stringify(await (await ui('/opened')).json())).toContain('(chrome) ');
  await page.screenshot({ path: path.join(OUT, '54-welcome-2.png') });
  live = { connected: true, version: '0.8.0' }; // Chrome has it: the guide says so by itself
  await expect(page.locator('#extLive')).toContainText('Connected. SwiftGet is in Chrome');
  await expect(page.locator('.cslist')).toBeHidden();
  await page.screenshot({ path: path.join(OUT, '54-welcome-done.png') });
  await page.unroute('**/api/ExtensionInfo');
  // The last page hands over to the tour ("Show me around"), or "Not now".
  await expect(page.locator('#wNext')).toHaveText('Show me around');
  await expect(page.locator('#wSkip')).toHaveText('Not now');
  await page.click('#wNext');
  await expect(page.locator('#veil')).toBeHidden();
  await expect(page.locator('#tourCard')).toBeVisible();
  await expect(page.locator('#tourTitle')).toHaveText('Download all game parts');
  await page.keyboard.press('Escape');
  await expect(page.locator('#tour')).toHaveCount(0);
  await expect.poll(() => JSON.parse(fs.readFileSync(path.join(work, 'data', 'settings.json'), 'utf8')).welcomed).toBe(true);
  // Not again on the next start.
  await page.reload();
  await expect(page.locator('#btnAdd')).toBeVisible();
  await page.waitForTimeout(800);
  await expect(page.locator('#veil')).toBeHidden();

  // Settings > General: the version, "Look for a newer SwiftGet" (not set up in tests), the guide again.
  await page.click('#btnSettings');
  await expect(page.locator('#setVersion')).toContainText('This is SwiftGet');
  await page.click('#setUpdCheck');
  await expect(page.locator('#setUpd')).toContainText('not set up yet');
  await page.click('#setWelcome');
  await expect(page.locator('#dlgTitle')).toHaveText('Getting started');
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
});

test('Problem report: Settings says a log is kept on this PC only, and the button saves one file on the Desktop', async () => {
  const { page } = app;
  const ui = (p) => fetch(`http://127.0.0.1:${UI}${p}`);
  await page.click('#btnSettings');
  await expect(page.locator('#setRepHint')).toContainText('never sends it anywhere');
  await expect(page.locator('#setRepHint')).toContainText('no passwords, cookies or logins');
  await page.locator('#setReport').scrollIntoViewIfNeeded();
  await page.click('#setReport');
  await expect(page.locator('#setRepOut')).toContainText('Saved on your Desktop: SwiftGet problem report');
  await expect.poll(async () => JSON.stringify(await (await ui('/opened')).json())).toContain('(problem report) ');
  await page.screenshot({ path: path.join(OUT, '73-problem-report.png') });
  await page.keyboard.press('Escape');
  await expect(page.locator('#veil')).toBeHidden();
});

test('Tour: the window dims, one part is lit, a card says what it does (every stop, three sizes)', async () => {
  const { page } = app;
  const titles = ['Download all game parts', 'Videos in the quality you want', 'Torrents: only the files you need',
    'Everything in its own folder', 'SwiftGet in Chrome', 'Like SwiftGet?'];
  const targets = ['#btnParts', '#omniForm', '#btnAdd', '#kinds', '#btnSettings', '#btnSupport'];
  // Settings > General starts it again.
  await page.click('#btnSettings');
  await page.click('#setTour');
  await expect(page.locator('#veil')).toBeHidden();
  await expect(page.locator('#tourCard')).toBeVisible();
  await expect(page.locator('#tourBack')).toBeHidden();
  // Where the light is, and that the card is whole, inside the window, and not over the lit part.
  const look = () => page.evaluate(() => {
    const b = (e) => { const r = e.getBoundingClientRect(); return { l: r.left, t: r.top, r: r.right, b: r.bottom }; };
    return { hole: b(document.querySelector('.tourhole')), card: b(document.querySelector('#tourCard')), W: innerWidth, H: innerHeight };
  });
  const settle = () => page.waitForTimeout(700); // the light glides for .45 s
  const check = async (i, size) => {
    await expect(page.locator('#tourTitle')).toHaveText(titles[i]);
    await expect(page.locator('#tourStep')).toHaveText(`Step ${i + 1} of 6`);
    await settle();
    const t = await page.locator(targets[i]).boundingBox();
    const { hole, card, W, H } = await look();
    const what = `${titles[i]} at ${size}`;
    // The light sits around its part (4 px around, cut at the window's edge).
    expect(hole.l, what).toBeLessThanOrEqual(Math.max(2, t.x) + 1); expect(hole.t, what).toBeLessThanOrEqual(Math.max(2, t.y) + 1);
    expect(hole.r, what).toBeGreaterThanOrEqual(Math.min(W - 2, t.x + t.width) - 1);
    expect(hole.b, what).toBeGreaterThanOrEqual(Math.min(H - 2, t.y + t.height) - 1);
    expect(hole.r - hole.l, what).toBeLessThan(t.width + 12);
    // The card is inside the window and does not cover the lit part.
    expect(card.l, what).toBeGreaterThanOrEqual(0); expect(card.t, what).toBeGreaterThanOrEqual(0);
    expect(card.r, what).toBeLessThanOrEqual(W); expect(card.b, what).toBeLessThanOrEqual(H);
    const overlap = card.l < hole.r && card.r > hole.l && card.t < hole.b && card.b > hole.t;
    expect(overlap, `card over the lit part: ${what}`).toBe(false);
    expect(await page.evaluate(spills), what).toEqual([]);
  };
  for (const [w, h] of [[900, 600], [1180, 760], [1600, 900]]) {
    await page.setViewportSize({ width: w, height: h });
    // Back to the first stop.
    for (let k = 5; k > 0 && await page.locator('#tourBack').isVisible(); k--) await page.click('#tourBack');
    await expect(page.locator('#tourBack')).toBeHidden();
    for (let i = 0; i < titles.length; i++) {
      // Game parts lives in the More menu: it is open for that stop only.
      await expect(page.locator('#moreMenu')).toBeVisible({ visible: i === 0 });
      await check(i, `${w}x${h}`);
      if (w === 1180) await page.screenshot({ path: path.join(OUT, `56-tour-${i + 1}.png`) });
      if (i < titles.length - 1) await page.click('#tourNext');
    }
  }
  await expect(page.locator('#tourNext')).toHaveText('Done');
  // The keyboard: Left goes back, Right goes on; nothing behind the tour reacts (Ctrl+L, clicks).
  await page.keyboard.press('ArrowLeft');
  await expect(page.locator('#tourTitle')).toHaveText(titles[4]);
  await page.keyboard.press('ArrowRight');
  await expect(page.locator('#tourTitle')).toHaveText(titles[5]);
  await page.keyboard.press('Control+l');
  expect(await page.evaluate(() => document.activeElement && document.activeElement.id)).not.toBe('omni');
  await page.mouse.click(20, 300);
  await expect(page.locator('#veil')).toBeHidden();
  await expect(page.locator('#tourCard')).toBeVisible();
  // Done ends it: no dimming left, the menu closed, the window works again.
  await page.click('#tourNext');
  await expect(page.locator('#tour')).toHaveCount(0);
  await expect(page.locator('#moreMenu')).toBeHidden();
  await page.click('#btnAdd');
  await expect(page.locator('#dlgTitle')).toHaveText(/Add/);
  await page.keyboard.press('Escape');
  // Skip tour ends it on any stop, and so does a box that must open meanwhile.
  await page.click('#btnSettings'); await page.click('#setTour');
  await page.click('#tourNext');
  await page.click('#tourSkip');
  await expect(page.locator('#tour')).toHaveCount(0);
  await page.click('#btnSettings'); await page.click('#setTour');
  await expect(page.locator('#tourCard')).toBeVisible();
  await page.evaluate(() => window.eval("ask('A question', 'Something needs an answer.', [['OK', 'primary']])"));
  await expect(page.locator('#tour')).toHaveCount(0);
  await page.keyboard.press('Escape');
  await page.setViewportSize({ width: 1180, height: 760 });
});

test('A newer SwiftGet: a quiet bar, Later keeps it away, Update now installs', async () => {
  const { page } = app;
  const calls = [];
  let latest = '9.9.9';
  await page.route('**/api/CheckUpdate', (r) => { calls.push('check'); return r.fulfill({ json: { result: { on: true, current: '0.9.1', latest, newer: true, notes: 'Faster game parts.' } } }); });
  await page.route('**/api/InstallUpdate', (r) => { calls.push('install'); return r.fulfill({ json: { error: 'Could not download the update (no internet?).' } }); });
  const look = () => page.evaluate(() => { localStorage.removeItem('updLooked'); return window.eval('lookForUpdate()'); });
  await look();
  await expect(page.locator('#updBar')).toContainText('SwiftGet 9.9.9 is out. Faster game parts.');
  await page.screenshot({ path: path.join(OUT, '54-update-bar.png') });
  expect(await page.evaluate(spills)).toEqual([]);
  await page.click('#updGo'); // a failed download says so and can be tried again
  await expect(page.locator('#toast')).toContainText('no internet');
  await expect(page.locator('#updGo')).toHaveText('Update now');
  await page.click('#updNo');
  await expect(page.locator('#updBar')).toBeHidden();
  await look(); // not this version again...
  await expect(page.locator('#updBar')).toBeHidden();
  latest = '9.9.10'; // ...but the next one
  await look();
  await expect(page.locator('#updBar')).toBeVisible();
  await page.click('#updNo');
  // Looked at once a day, and not at all when switched off.
  let n = calls.filter((x) => x === 'check').length;
  await page.evaluate(() => window.eval('lookForUpdate()'));
  await page.click('#btnSettings');
  await page.locator('#setUpdAuto').uncheck();
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  await look();
  expect(calls.filter((x) => x === 'check').length).toBe(n);
  await page.evaluate(async () => { const s = await window.go.bridge.App.GetSettings(); await window.go.bridge.App.SaveSettings({ ...s, noUpdateCheck: false }); });
  await page.unroute('**/api/CheckUpdate'); await page.unroute('**/api/InstallUpdate');
});

test('Logins for sites, and FTP links', async () => {
  const { page } = app;
  // Without a login the private FTP file says what to do.
  const link = `ftp://${FTP}/private/300000/tea-ledger.bin`;
  await addLink(page, link);
  const r = row(page, 'tea-ledger.bin');
  await expect(r).toBeVisible();
  await r.click();
  await expect(page.locator('#dBanners .banner.bad')).toContainText('username and password', { timeout: 20000 });
  // Save a login in Settings > Sites and folders.
  await page.click('#btnSettings');
  await page.click('#sp-sites');
  await page.click('#setAddLogin');
  const lr = page.locator('#setLogins .rulerow').last();
  await lr.locator('.rsite').fill('127.0.0.1');
  await lr.locator('.ruser').fill('tea');
  await lr.locator('.rpass').fill('leaf');
  await page.screenshot({ path: path.join(OUT, '55-settings-logins.png') });
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  const lj = fs.readFileSync(path.join(work, 'data', 'logins.json'), 'utf8');
  expect(lj).toContain('127.0.0.1');
  expect(lj).not.toContain('leaf');
  // Resume: now it downloads, with the same bytes.
  await r.click({ button: 'right' });
  await page.locator('#ctxMenu .mi', { hasText: 'Resume' }).click();
  await expect(r.locator('.qs')).toHaveClass(/done/, { timeout: 30000 });
  // The password never comes back to the window; it shows as saved.
  await page.click('#btnSettings');
  await page.click('#sp-sites');
  await expect(page.locator('#setLogins .rpass').first()).toHaveAttribute('placeholder', /saved/);
  await expect(page.locator('#setLogins .rpass').first()).toHaveValue('');
  await page.locator('#dlgBtns button', { hasText: 'Save' }).click(); // keeps the saved password
  await expect(page.locator('#veil')).toBeHidden();
  await addLink(page, `ftp://${FTP}/private/40000/tea-notes.bin`);
  await expect(row(page, 'tea-notes.bin').locator('.qs')).toHaveClass(/done/, { timeout: 30000 });
});

test('New episodes from a feed, and the phone remote', async () => {
  const { page } = app;
  await fetch(`${SITE}/feed-set?n=2`);
  await page.click('#kFeeds');
  await expect(page.locator('#dlgTitle')).toHaveText('New episodes');
  await page.fill('#fdLink', `${SITE}/feed/tea-show.xml`);
  await page.fill('#fdWords', '1080p -720p');
  await page.click('#fdAdd');
  const fr = page.locator('#fdList .fdrow');
  await expect(fr).toHaveCount(1);
  await expect(fr).toContainText('Tea Garden Show');
  // What was there before is not downloaded; a new episode is.
  await fr.locator('.fdlook').click();
  await expect(page.locator('#toast')).toContainText('Nothing new');
  await fetch(`${SITE}/feed-set?n=3`);
  await fr.locator('.fdlook').click();
  await expect(page.locator('#toast')).toContainText('Downloading 1 new');
  await fr.locator('.fdshow').click();
  await expect(fr.locator('.fditem')).toHaveCount(3);
  await page.screenshot({ path: path.join(OUT, '56-new-episodes.png') });
  await page.getByRole('button', { name: 'Close' }).click();
  await expect(page.locator('#veil')).toBeHidden();
  const f = path.join(work, 'dl', 'TV Shows', 'Tea Garden Show', 'Tea.Garden.Show.S01E03.1080p.mkv');
  const g = path.join(work, 'dl', 'Videos', 'Tea.Garden.Show.S01E03.1080p.mkv');
  await expect.poll(() => fs.existsSync(f) || fs.existsSync(g), { timeout: 30000 }).toBe(true);
  // Stop following.
  await page.click('#kFeeds');
  await page.locator('#fdList .fdrm').click();
  await expect(page.locator('#fdList')).toContainText('You follow no feeds yet');
  await page.getByRole('button', { name: 'Close' }).click();

  // The phone remote: a QR code and a link; the phone page lists and adds.
  await page.click('#btnSettings');
  await page.click('#sp-phone');
  await page.click('#setRemoteOn');
  await expect(page.locator('#setRemoteQR')).toBeVisible();
  const link = await page.locator('#setRemoteLink').textContent();
  expect(link).toMatch(/^http:\/\/127\.0\.0\.1:\d+\/r\/[0-9a-f]{32}\/$/);
  await page.screenshot({ path: path.join(OUT, '57-phone-remote.png') });
  const phone = await browser.newPage({ viewport: { width: 390, height: 780 } });
  await phone.goto(link);
  await expect(phone.locator('#list li').first()).toBeVisible();
  await phone.fill('#l', `${SITE}/file/30000/from-the-phone.bin`);
  await phone.locator('#f button').click();
  await expect(phone.locator('#toast')).toContainText('Added 1');
  await expect(phone.locator('#list li', { hasText: 'from-the-phone.bin' })).toBeVisible();
  await phone.screenshot({ path: path.join(OUT, '58-phone-remote-page.png') });
  await expect(row(page, 'from-the-phone.bin')).toBeVisible();
  await page.click('#setRemoteOff');
  await expect(page.locator('#setRemoteOn')).toBeVisible();
  await phone.reload();
  await expect(phone.locator('body')).toContainText('The remote is off');
  await phone.close();
  await page.getByRole('button', { name: 'Cancel' }).click();
  // The same from the left list, with the steps and a "cannot open it?" list.
  await page.click('#kPhone');
  await expect(page.locator('#dlgBody')).toContainText('same Wi-Fi');
  await page.click('#rmOn');
  await expect(page.locator('#rmQR')).toBeVisible();
  const l2 = await page.locator('#rmLink').textContent();
  expect(l2).toMatch(/\/r\/[0-9a-f]{32}\/$/);
  await page.locator('.rmhelp summary').click();
  await expect(page.locator('.rmhelp')).toContainText('guest');
  await page.screenshot({ path: path.join(OUT, '60-phone-remote-box.png') });
  // Closing and opening again shows the same link (it stays on).
  await page.getByRole('button', { name: 'Close' }).click();
  await page.click('#kPhone');
  await expect(page.locator('#rmLink')).toHaveText(l2);
  await page.click('#rmOff');
  await expect(page.locator('#rmOn')).toBeVisible();
  await page.getByRole('button', { name: 'Close' }).click();
});

test('Phone page: manage downloads, get a finished file, When done, a torrent box, search and a video box', async () => {
  const { page } = app;
  await page.click('#kPhone');
  await page.click('#rmOn');
  const link = (await page.locator('#rmLink').textContent()).trim();
  await page.getByRole('button', { name: 'Close' }).click();
  const phone = await browser.newPage({ viewport: { width: 390, height: 800 }, isMobile: true, hasTouch: true });
  const errs = [];
  phone.on('pageerror', (e) => errs.push(String(e)));
  const closeSheet = () => phone.locator('#veil').click({ position: { x: 20, y: 20 } });
  await phone.goto(link);
  // Finished files: tap one, save it on the phone (it is the real file).
  await phone.click('.seg button[data-f="done"]');
  await phone.locator('#list li', { hasText: 'from-the-phone.bin' }).first().click();
  const save = phone.locator('#sheet a', { hasText: 'Save on this phone' });
  await expect(save).toBeVisible();
  const got = await phone.request.get(await save.evaluate((a) => a.href));
  expect(got.status()).toBe(200);
  expect((await got.body()).length).toBe(30000);
  expect(got.headers()['content-disposition']).toContain('from-the-phone.bin');
  await phone.screenshot({ path: path.join(OUT, '64-phone-finished.png') });
  await closeSheet();
  // A slow download from the phone (never asks where on the computer), its own speed limit, then remove + delete.
  await phone.fill('#l', `${SITE}/file/6000000/slow-phone.bin?rate=60000`);
  await phone.click('#go');
  await expect(phone.locator('#toast')).toContainText('Added 1');
  await phone.click('.seg button[data-f="active"]');
  await phone.locator('#list li', { hasText: 'slow-phone.bin' }).click();
  await phone.locator('#sheet button', { hasText: 'Limit its speed' }).click();
  await phone.fill('#sheet input', '20');
  await phone.locator('#sheet button', { hasText: 'Save' }).click();
  await expect(phone.locator('#toast')).toContainText('20 KB/s');
  await expect.poll(async () => (await viewOf(page, 'slow-phone.bin')).limit).toBe(20 * 1024);
  expect((await viewOf(page, 'slow-phone.bin')).status).not.toBe('asking');
  await phone.locator('#list li', { hasText: 'slow-phone.bin' }).click();
  await expect(phone.locator('#sheet button', { hasText: 'Speed limit: 20 KB/s' })).toBeVisible();
  await phone.screenshot({ path: path.join(OUT, '65-phone-actions.png') });
  await phone.locator('#sheet button', { hasText: 'Remove' }).click();
  await phone.screenshot({ path: path.join(OUT, '66-phone-remove.png') });
  await phone.locator('#sheet button', { hasText: 'Remove and delete the file' }).click();
  await expect(phone.locator('#toast')).toContainText('file deleted');
  await expect(row(page, 'slow-phone.bin')).toHaveCount(0);
  // Pause all / Resume all.
  await phone.fill('#l', `${SITE}/file/3000000/pause-phone.bin?rate=100000`);
  await phone.click('#go');
  await expect.poll(async () => (await viewOf(page, 'pause-phone.bin'))?.status, { timeout: 15000 }).toBe('running');
  await phone.click('#pa');
  await expect.poll(async () => (await viewOf(page, 'pause-phone.bin')).status).toBe('paused');
  await phone.click('#ra');
  await expect.poll(async () => (await viewOf(page, 'pause-phone.bin')).status, { timeout: 15000 }).not.toBe('paused');
  // When done, chosen on the phone, shows in the window (and back off).
  await phone.click('#wd');
  await phone.locator('#sheet .choice', { hasText: 'Shut down the computer' }).click();
  await phone.screenshot({ path: path.join(OUT, '67-phone-when-done.png') });
  await phone.locator('#sheet button', { hasText: 'OK' }).click();
  await expect(page.locator('#btnWhenDone .wdw')).toHaveText('Then shut down');
  await expect(phone.locator('#whenLine')).toContainText('shut down');
  await phone.click('#wd');
  await phone.locator('#sheet .choice', { hasText: 'Do nothing' }).click();
  await phone.locator('#sheet button', { hasText: 'OK' }).click();
  await expect(page.locator('#btnWhenDone .wdw')).toHaveCount(0);
  // A torrent already in the list is refused in plain words; taken off, it comes back with the phone's ticks.
  await phone.fill('#l', `${SITE}/torrent/Tea-Film.torrent`);
  await phone.click('#go');
  await expect(phone.locator('#sheet h2')).toHaveText('Tea Film.mkv', { timeout: 30000 });
  await phone.locator('#sheet button', { hasText: 'Download' }).click();
  await expect(phone.locator('#toast')).toContainText('already in the list');
  await closeSheet();
  await phone.click('.seg button[data-f="all"]');
  await phone.locator('#list li', { hasText: 'Tea Film.mkv' }).first().click();
  await phone.locator('#sheet button', { hasText: 'Remove' }).click();
  await phone.locator('#sheet button', { hasText: 'Take off the list' }).click();
  await expect(phone.locator('#toast')).toContainText('the file stays');
  await phone.fill('#l', `${SITE}/torrent/Tea-Film.torrent`);
  await phone.click('#go');
  await expect(phone.locator('#sheet .foot')).toContainText('Ticked 1 of 1', { timeout: 30000 });
  await phone.screenshot({ path: path.join(OUT, '68-phone-torrent.png') });
  await phone.locator('#sheet button', { hasText: 'Download' }).click();
  await expect(phone.locator('#toast')).toContainText('torrent was added');
  await expect(row(page, 'Tea Film.mkv')).toBeVisible();
  // Words search; a video result opens the phone's video box and downloads.
  await phone.fill('#l', 'tea');
  await phone.click('#go');
  await expect(phone.locator('#sheet .spin')).toContainText('found', { timeout: 60000 });
  await expect(phone.locator('#sheet .res')).toHaveCount(6);
  await phone.screenshot({ path: path.join(OUT, '69-phone-search.png') });
  await phone.locator('#sheet .res', { hasText: 'Oolong' }).click();
  await expect(phone.locator('#sheet h2')).toContainText('Oolong', { timeout: 60000 });
  await expect(phone.locator('#sheet .choice').first()).toBeVisible();
  await phone.screenshot({ path: path.join(OUT, '70-phone-video.png') });
  await phone.locator('#sheet button', { hasText: 'Download' }).click();
  await expect(phone.locator('#toast')).toContainText('Added 1 video');
  // Find in the list: only the rows with those letters; a long name is shown whole.
  await phone.click('.seg button[data-f="all"]');
  await phone.fill('#find', 'from-the-PHONE');
  await expect(phone.locator('#list li.row')).toHaveCount(1);
  await expect(phone.locator('#list li.row .w')).toContainText('Done');
  await phone.fill('#find', 'no-such-name');
  await expect(phone.locator('#list')).toContainText('Nothing with those letters');
  await phone.fill('#find', '');
  // Nothing on the phone page reaches past the screen's edge.
  const spill = await phone.evaluate(() => [...document.querySelectorAll('body *')].filter((e) => {
    const r = e.getBoundingClientRect();
    return r.width > 0 && r.right > innerWidth + 1;
  }).map((e) => e.tagName + '.' + e.className));
  expect(spill).toEqual([]);
  expect(errs).toEqual([]);
  await phone.close();
  await page.click('#kPhone');
  await page.click('#rmOff');
  await page.getByRole('button', { name: 'Close' }).click();
});

test('Telegram: a bot key, pairing with a code, a link from Telegram downloads and a done message comes back', async () => {
  const { page } = app;
  const tg = async (what, q) => fetch(`${SITE}/tg-${what}?` + new URLSearchParams(q));
  const last = async (chat) => (await (await tg('last', { chat })).json()).text;
  // Every text so far: a download of an earlier test may finish (and be told) at any moment.
  const all = async (chat) => (await (await tg('last', { chat })).json()).all.join('\n');
  await page.click('#btnSettings');
  await page.click('#sp-phone');
  await expect(page.locator('#setTg')).toContainText('@BotFather');
  await page.fill('#tgKey', 'not a key');
  await page.click('#tgSet');
  await expect(page.locator('#tgErr')).toContainText('not a bot key');
  await page.fill('#tgKey', '123456789:AAHteaTEAteaTEAteaTEAteaTEAteaTEA_x');
  await page.click('#tgSet');
  await expect(page.locator('#tgCode')).toHaveText(/^\d{6}$/);
  await expect(page.locator('#setTg')).toContainText('@TeaBot');
  await page.screenshot({ path: path.join(OUT, '71-telegram-code.png') });
  const code = (await page.locator('#tgCode').textContent()).trim();
  await tg('say', { chat: 42, user: 'tester', text: '/start ' + code });
  await expect.poll(() => all(42), { timeout: 20000 }).toContain('Paired with SwiftGet');
  await page.getByRole('button', { name: 'Cancel' }).click();
  await page.click('#btnSettings');
  await page.click('#sp-phone');
  await expect(page.locator('#tgPaired')).toContainText('@tester');
  await expect(page.locator('#tgDone')).toBeChecked();
  await page.screenshot({ path: path.join(OUT, '72-telegram-paired.png') });
  await page.getByRole('button', { name: 'Cancel' }).click();
  // Someone else's chat is not obeyed.
  await tg('say', { chat: 99, user: 'stranger', text: `${SITE}/file/20000/stranger.bin` });
  await expect.poll(() => last(99), { timeout: 20000 }).toContain('only answers its owner');
  // A link from Telegram downloads; the done message goes back to Telegram.
  await tg('say', { chat: 42, user: 'tester', text: `${SITE}/file/20000/from-telegram.bin` });
  await expect(row(page, 'from-telegram.bin').locator('.qs.done')).toBeVisible({ timeout: 30000 });
  await expect.poll(() => all(42), { timeout: 20000 }).toContain('Downloaded: from-telegram.bin');
  await expect(row(page, 'stranger.bin')).toHaveCount(0);
  await tg('say', { chat: 42, user: 'tester', text: 'List' });
  await expect.poll(() => last(42), { timeout: 20000 }).toContain('Speed:');
  // A torrent: take Tea Quest off the list from Telegram, then send its .torrent file into the chat,
  // tick "Only English" there, download; later change the ticks of the running torrent.
  const keyOf = async (prefix) => {
    const k = (await (await tg('last', { chat: 42 })).json()).keys;
    for (const row of (k && k.inline_keyboard) || []) for (const b of row) if (b.callback_data.startsWith(prefix)) return b.callback_data;
    return '';
  };
  const quest = await viewOf(page, 'Tea Quest');
  await tg('press', { chat: 42, data: 'rm:' + quest.id + ':0' });
  await expect.poll(() => last(42), { timeout: 20000 }).toContain('the file stays');
  await expect(row(page, 'Tea Quest')).toHaveCount(0);
  const torrent = await (await fetch(`${SITE}/torrent/Tea-Quest.torrent`)).arrayBuffer();
  await fetch(`${SITE}/tg-sayfile?chat=42&name=Tea-Quest.torrent`, { method: 'POST', body: torrent });
  await expect.poll(() => keyOf('tch:'), { timeout: 30000 }).not.toBe('');
  await tg('press', { chat: 42, data: await keyOf('tch:') });
  await expect.poll(() => last(42), { timeout: 20000 }).toContain('Tap a line to tick');
  await tg('press', { chat: 42, data: (await keyOf('ta:')).replace(/:all$/, ':en') });
  await expect.poll(() => last(42), { timeout: 20000 }).toMatch(/Ticked (\d+) of (?!\1\b)\d+ files/);
  await tg('press', { chat: 42, data: await keyOf('tgo:') });
  await expect.poll(() => last(42), { timeout: 20000 }).toContain('Downloading the torrent Tea Quest');
  await expect(row(page, 'Tea Quest')).toBeVisible();
  const files = await page.evaluate(async (id) => (await window.go.bridge.App.TorrentFiles(id)).files, (await viewOf(page, 'Tea Quest')).id);
  expect(files.some((f) => f.lang && f.lang !== 'english' && f.want)).toBe(false);
  expect(files.some((f) => f.want)).toBe(true);
  // Details of it, and Choose files: tick everything, save.
  const q2 = (await viewOf(page, 'Tea Quest')).id;
  await tg('press', { chat: 42, data: 'd:' + q2 });
  await expect.poll(() => last(42), { timeout: 20000 }).toContain('files ticked');
  await tg('press', { chat: 42, data: 'cf:' + q2 });
  await expect.poll(() => keyOf('tgo:'), { timeout: 20000 }).not.toBe('');
  await tg('press', { chat: 42, data: (await keyOf('ta:')) });
  await expect.poll(async () => { const t = await last(42); const m = t.match(/Ticked (\d+) of (\d+)/); return m && m[1] === m[2]; }, { timeout: 20000 }).toBe(true);
  await tg('press', { chat: 42, data: await keyOf('tgo:') });
  await expect.poll(async () => (await page.evaluate(async (id) => (await window.go.bridge.App.TorrentFiles(id)).files, q2)).every((f) => f.want || f.pad), { timeout: 20000 }).toBe(true);
  // The speed limit for everything, from Telegram.
  await tg('say', { chat: 42, user: 'tester', text: '/speed' });
  await expect.poll(() => last(42), { timeout: 20000 }).toContain('Speed limit for all downloads');
  await tg('press', { chat: 42, data: 'sl:300' });
  await expect.poll(async () => (await page.evaluate(() => window.go.bridge.App.GetSettings())).speedLimit, { timeout: 20000 }).toBe(300 * 1024);
  await tg('press', { chat: 42, data: 'sl:0' });
  await expect.poll(async () => (await page.evaluate(() => window.go.bridge.App.GetSettings())).speedLimit || 0, { timeout: 20000 }).toBe(0);
  // Stop forgets the bot.
  await page.click('#btnSettings');
  await page.click('#sp-phone');
  await page.click('#tgOff');
  await expect(page.locator('#tgKey')).toBeVisible();
  await page.getByRole('button', { name: 'Cancel' }).click();
});

test('Select many downloads: Ctrl+click, Shift+click, Select all, then remove them together', async () => {
  const { page } = app;
  await page.click('#btnAdd');
  await page.locator('#dlgBody textarea').fill([`${SITE}/gone-a.bin`, `${SITE}/gone-b.bin`, `${SITE}/gone-c.bin`].join('\n'));
  await page.locator('#dlgBtns button', { hasText: /^(Add|Download)/ }).last().click();
  await expect(page.locator('#veil')).toBeHidden();
  for (const n of ['gone-a.bin', 'gone-b.bin', 'gone-c.bin']) await expect(row(page, n).locator('.qs')).toHaveClass(/problem/, { timeout: 20000 });
  await page.click('.chip[data-f="problem"]');
  // Ctrl+click two.
  await row(page, 'gone-a.bin').click();
  await row(page, 'gone-b.bin').click({ modifiers: ['Control'] });
  await expect(page.locator('#dMulti')).toBeVisible();
  await expect(page.locator('#mName')).toHaveText('2 downloads selected');
  await expect(row(page, 'gone-a.bin')).toHaveClass(/picked/);
  // Ctrl+click again takes one out: back to one download.
  await row(page, 'gone-b.bin').click({ modifiers: ['Control'] });
  await expect(page.locator('#dMulti')).toBeHidden();
  // Shift+click picks everything between.
  await row(page, 'gone-a.bin').click();
  await row(page, 'gone-c.bin').click({ modifiers: ['Shift'] });
  await expect(page.locator('#mName')).toHaveText(/^\d+ downloads selected$/);
  await page.keyboard.press('Escape');
  await expect(page.locator('#dMulti')).toBeHidden();
  // Select all shown (the Problems list), right-click menu, then remove them all.
  await page.click('#selAll');
  const n = Number(await page.locator('#cProblem').textContent());
  expect(n).toBeGreaterThanOrEqual(3);
  await expect(page.locator('#mName')).toHaveText(n + ' downloads selected');
  await expect(page.locator('#mMeta')).toContainText(n + ' with a problem');
  await page.screenshot({ path: path.join(OUT, '59-many-selected.png') });
  await row(page, 'gone-b.bin').click({ button: 'right' });
  await expect(page.locator('#ctxMenu .mi', { hasText: 'Remove ' + n })).toBeVisible();
  await page.keyboard.press('Escape');
  await page.locator('#mActions button', { hasText: 'Remove' }).click();
  await expect(page.locator('#dlgTitle')).toHaveText('Remove ' + n + ' downloads?');
  await page.locator('#dlgBtns button', { hasText: 'Remove from list' }).click();
  await expect(page.locator('#cProblem')).toHaveText('0');
  await expect(row(page, 'gone-a.bin')).toHaveCount(0);
  await expect(page.locator('#dMulti')).toBeHidden();
  // Ctrl+A in the whole list picks everything shown.
  await page.click('.chip[data-f="all"]');
  await page.locator('#qlist .qi:visible').first().click();
  await page.keyboard.press('Control+a');
  await expect(page.locator('#mName')).toHaveText(/downloads selected/);
  await page.keyboard.press('Escape');
  await expect(page.locator('#dMulti')).toBeHidden();
});

// Nothing may run outside its box (user request, 4 Dec: "this is out of the box, I don't want inconsistencies like this").
function spills() {
  const bad = [];
  const de = document.documentElement;
  if (de.scrollWidth > de.clientWidth) bad.push('page scrolls sideways');
  for (const e of document.querySelectorAll('body *')) {
    if (e.closest('svg') || e.closest('[hidden]') || ['TABLE', 'TBODY', 'THEAD', 'TR'].includes(e.tagName)) continue;
    const cs = getComputedStyle(e);
    if (cs.display === 'none' || cs.display === 'inline' || cs.display === 'contents' || cs.visibility === 'hidden' || cs.overflowX !== 'visible') continue;
    if (e.clientWidth > 0 && e.scrollWidth > e.clientWidth + 1) {
      bad.push((e.id ? '#' + e.id : e.tagName.toLowerCase() + '.' + [...e.classList].join('.')) + ' ' + e.scrollWidth + '>' + e.clientWidth + ' "' + (e.textContent || '').trim().slice(0, 50) + '"');
    }
  }
  return bad;
}

test('fits the smallest and a big window, nothing spills out of its box, and no script errors', async () => {
  const { page } = app;
  for (const [w, h] of [[900, 600], [1180, 760], [1600, 900]]) {
    await page.setViewportSize({ width: w, height: h });
    await sleep(300);
    expect(await page.evaluate(spills), `main window at ${w}x${h}`).toEqual([]);
    const top = await page.locator('.top').boundingBox();
    expect(top.height, 'top area height').toBeLessThan(220);
    await page.screenshot({ path: path.join(OUT, `4-size-${w}x${h}.png`) });
    await page.click('#btnSettings');
    await expect(page.locator('.setnavb').first()).toBeVisible(); // Settings reads a lot first (slow on a busy PC)
    for (const b of await page.locator('.setnavb').all()) {
      await b.click();
      expect(await page.evaluate(spills), `Settings > ${await b.textContent()} at ${w}x${h}`).toEqual([]);
    }
    await page.keyboard.press('Escape');
    await page.click('#btnAdd');
    await page.fill('#dlg textarea', 'https://example.com/' + 'a-very-long-name-'.repeat(12) + '.zip');
    expect(await page.evaluate(spills), `Add box at ${w}x${h}`).toEqual([]);
    await page.keyboard.press('Escape');
  }
  // A slow Settings box never pops up later over (or after) a box opened meanwhile.
  await page.evaluate(() => {
    const A = window.go.bridge.App; window.__gs = A.GetSettings;
    A.GetSettings = (...x) => new Promise((r) => setTimeout(r, 1500)).then(() => window.__gs(...x));
  });
  await page.click('#btnSettings');
  await page.click('#btnAdd');
  await expect(page.locator('#dlgTitle')).toHaveText(/Add/);
  await page.keyboard.press('Escape');
  await sleep(6000); // Settings reads several things before it opens
  await expect(page.locator('#veil')).toBeHidden();
  await page.evaluate(() => { window.go.bridge.App.GetSettings = window.__gs; });
  expect(pageErrors).toEqual([]);
});

// Saving a page and downloading a game in parts are two clear choices (20 Dec);
// picking the wrong one offers the other.
test('Download all game parts and Save this page are separate, and each offers the other', async () => {
  const { page } = app;
  const PASTE = `${SITE}/paste/#secret-key`;
  const pick = async (link, what) => {
    await page.click('#omni');
    await page.fill('#omni', link);
    await page.locator('#omniMenu .mi', { hasText: what }).click();
  };
  for (const [w, h] of [[900, 600], [1180, 760], [1600, 900]]) {
    await page.setViewportSize({ width: w, height: h });
    // The box: only the game, every part ticked, ready to download.
    await pick(PASTE, 'Download all game parts');
    await expect(page.locator('#gParts')).toBeVisible({ timeout: 60000 });
    await expect(page.locator('#gTabs')).toBeHidden();
    await expect(page.locator('#gFoot')).toBeHidden();
    await expect(page.locator('#gWatch')).toBeHidden();
    await expect(page.locator('#gHasParts')).toBeHidden();
    const n = await page.locator('#gParts .grow').count();
    expect(n).toBeGreaterThan(3);
    await expect(page.locator('#gParts .grow input:checked')).toHaveCount(n);
    await expect(page.locator('#gPartsGo0')).toHaveText(`Download ${n} parts`);
    expect(await page.evaluate(spills), `game parts at ${w}x${h}`).toEqual([]);
    // All of it fits, from the game's name to the Download button (only the list itself scrolls).
    expect(await page.locator('#gBody').evaluate((e) => [e.scrollTop, e.scrollHeight - e.clientHeight]), `no cut at ${w}x${h}`).toEqual([0, 0]);
    await page.screenshot({ path: path.join(OUT, `62-parts-${w}.png`) });
    // The whole page instead, which says that it has game parts; and back.
    await page.click('#gWhole');
    await expect(page.locator('#gTabs')).toBeVisible();
    await expect(page.locator('#gSave')).toBeVisible();
    await expect(page.locator('#gHasParts')).toContainText(`This page has ${n} game parts.`);
    expect(await page.evaluate(spills), `page with parts at ${w}x${h}`).toEqual([]);
    await page.screenshot({ path: path.join(OUT, `63-page-with-parts-${w}.png`) });
    await page.click('#gShowParts');
    await expect(page.locator('#gPartsGo0')).toBeVisible();
    await page.keyboard.press('Escape');
    await expect(page.locator('#gveil')).toBeHidden();
    // "Save this page" on the same link opens the page, not the game.
    await pick(PASTE, 'Save this page');
    await expect(page.locator('#gHasParts')).toBeVisible({ timeout: 60000 });
    await page.keyboard.press('Escape');
    // A page without parts says so, and offers to save it.
    await more(page, '#btnParts');
    await expect(page.locator('#dlgTitle')).toHaveText('Download all game parts');
    expect(await page.evaluate(spills), `parts link box at ${w}x${h}`).toEqual([]);
    await page.screenshot({ path: path.join(OUT, `64-parts-link-${w}.png`) });
    await page.fill('#grabLink', `${SITE}/article`);
    await page.press('#grabLink', 'Enter');
    await expect(page.locator('#dlgTitle')).toHaveText('No game parts found', { timeout: 30000 });
    expect(await page.evaluate(spills), `no parts at ${w}x${h}`).toEqual([]);
    await page.screenshot({ path: path.join(OUT, `65-no-parts-${w}.png`) });
    await page.click('#noPartsSave');
    await expect(page.locator('#gTitle')).toHaveText('Coffee Growing Guide');
    await expect(page.locator('#gHasParts')).toBeHidden();
    await expect(page.locator('#veil')).toBeHidden();
    await page.keyboard.press('Escape');
    await expect(page.locator('#gveil')).toBeHidden();
  }
  await page.setViewportSize({ width: 1180, height: 760 });
  expect(pageErrors).toEqual([]);
});

// The cup in the top bar (design A, 20 Dec): quiet, and one click to the card page and the wallet.
test('Support SwiftGet: the cup opens card and crypto, the address copies exactly', async () => {
  const { page } = app;
  const ADDR = 'TTestOnlyDoNotSendAnything00000000';
  for (const [w, h] of [[900, 600], [1180, 760], [1600, 900]]) {
    await page.setViewportSize({ width: w, height: h });
    expect(await page.evaluate(spills), `top bar at ${w}x${h}`).toEqual([]);
    await page.click('#btnSupport');
    await expect(page.locator('#dlgTitle')).toHaveText('Support SwiftGet');
    await expect(page.locator('.supinfo')).toHaveText('CoinUSDTNetworkTron (TRC20)Minimum1 USDT');
    await expect(page.locator('.supnote')).toHaveText('Other coins or networks can be lost.');
    await expect(page.locator('#supAddr')).toHaveText(ADDR);
    expect((await page.locator('#supQR svg path').first().getAttribute('d')).length).toBeGreaterThan(1000);
    // The box fits without scrolling, and the address stays on one line.
    expect(await page.locator('#dlg').evaluate((e) => e.scrollHeight - e.clientHeight)).toBe(0);
    expect((await page.locator('#supAddr').boundingBox()).height).toBeLessThan(24);
    expect(await page.evaluate(spills), `support box at ${w}x${h}`).toEqual([]);
    await page.screenshot({ path: path.join(OUT, `66-support-${w}.png`) });
    if (w === 900) await page.click('#dlg .supx');
    if (w === 1180) await page.keyboard.press('Escape');
    if (w < 1600) { await expect(page.locator('#veil')).toBeHidden(); }
  }
  await page.click('#supCopy');
  await expect(page.locator('#supCopy')).toHaveText('Copied');
  await expect.poll(async () => (await fetch(`http://127.0.0.1:${UI}/copied`)).text()).toBe(ADDR);
  await page.click('#supCard');
  await expect.poll(async () => (await (await fetch(`http://127.0.0.1:${UI}/opened`)).json())).toContain('https://example.com/coffee');
  await page.keyboard.press('Escape');
  await page.setViewportSize({ width: 1180, height: 760 });
  expect(pageErrors).toEqual([]);
});

test('The one box at the top: a link downloads or grabs the page, words search; More menu; Ctrl+L', async () => {
  const { page } = app;
  await page.setViewportSize({ width: 1180, height: 760 });
  // Ctrl+L goes to the box; a link offers Download / Grab / Search.
  await page.click('.detail');
  await page.keyboard.press('Control+L');
  await expect(page.locator('#omni')).toBeFocused();
  await page.keyboard.type(`${SITE}/file/1000/one-box.bin`);
  await expect(page.locator('#omniMenu .mi')).toHaveText(['Download this link', 'Download all game parts', 'Save this page (text, pictures, files)', 'Search for it']);
  await page.screenshot({ path: path.join(OUT, '61-one-box.png') });
  await page.keyboard.press('Enter');
  await expect(page.locator('#dlgTitle')).toHaveText(/Add/);
  await expect(page.locator('#dlg textarea')).toHaveValue(`${SITE}/file/1000/one-box.bin`);
  await page.keyboard.press('Escape');
  // Arrow down twice picks "Save this page".
  await page.click('#omni');
  await page.keyboard.type(`${SITE}/site/green`);
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('ArrowDown');
  await page.keyboard.press('Enter');
  await expect(page.locator('#gveil')).toBeVisible();
  await page.keyboard.press('Escape');
  await expect(page.locator('#gveil')).toBeHidden();
  // Words search.
  await page.click('#omni');
  await page.keyboard.type('green tea');
  await expect(page.locator('#omniMenu .mi')).toHaveText(['Search for "green tea"']);
  await page.keyboard.press('Enter');
  await expect(page.locator('#srQuery')).toHaveValue('green tea');
  await page.keyboard.press('Escape');
  // Pasting a link into the box stays in the box (no Add box pops up).
  await page.click('#omni');
  await page.evaluate(() => { const dt = new DataTransfer(); dt.setData('text', 'https://example.com/x.zip'); document.getElementById('omni').dispatchEvent(new ClipboardEvent('paste', { clipboardData: dt, bubbles: true })); });
  await expect(page.locator('#veil')).toBeHidden();
  await page.keyboard.press('Escape');
  // Right-click in a text box: Paste / Copy / Cut / Select all, no keyboard needed (user request, 7 Dec).
  await fetch(`http://127.0.0.1:${UI}/clip`, { method: 'POST', body: 'oolong tea' });
  await page.fill('#omni', '');
  await page.click('#omni', { button: 'right' });
  await expect(page.locator('#ctxMenu .mi')).toHaveText(['Paste', 'Select all']);
  await page.screenshot({ path: path.join(OUT, '61b-text-menu.png') });
  await page.locator('#ctxMenu .mi', { hasText: 'Paste' }).click();
  await expect(page.locator('#omni')).toHaveValue('oolong tea');
  await expect(page.locator('#omniMenu .mi')).toHaveText(['Search for "oolong tea"']); // it reacts like typing
  await page.click('#omni', { button: 'right' });
  await page.locator('#ctxMenu .mi', { hasText: 'Select all' }).click();
  await page.click('#omni', { button: 'right' });
  await expect(page.locator('#ctxMenu .mi')).toHaveText(['Cut', 'Copy', 'Paste', 'Select all']);
  await page.locator('#ctxMenu .mi', { hasText: 'Copy' }).click();
  await expect.poll(async () => (await fetch(`http://127.0.0.1:${UI}/copied`)).text()).toBe('oolong tea');
  await page.click('#omni', { button: 'right' });
  await page.locator('#ctxMenu .mi', { hasText: 'Cut' }).click();
  await expect(page.locator('#omni')).toHaveValue('');
  await page.keyboard.press('Escape');
  // More menu: opens under its button, Escape closes it.
  await page.click('#btnMore');
  const mb = await page.locator('#moreMenu').boundingBox();
  const bb = await page.locator('#btnMore').boundingBox();
  expect(mb.y).toBeGreaterThan(bb.y + bb.height - 1);
  expect(mb.y).toBeLessThan(bb.y + bb.height + 20);
  await page.screenshot({ path: path.join(OUT, '62-more-menu.png') });
  await page.keyboard.press('Escape');
  await expect(page.locator('#moreMenu')).toBeHidden();
  // Our own tick boxes still tick (Settings > Downloads).
  await page.click('#btnSettings');
  const ck = page.locator('.setpage input[type=checkbox]').first();
  const was = await ck.isChecked();
  await ck.click();
  expect(await ck.isChecked()).toBe(!was);
  await ck.click();
  await page.screenshot({ path: path.join(OUT, '63-settings-graphite.png') });
  await page.keyboard.press('Escape');
});
