// SwiftGet was updated and brought a newer Chrome extension: the one Chrome
// runs takes the new files by itself (nobody presses Reload), and one that
// Chrome loaded from some other folder does not reload for ever.
import { test, expect, chromium } from '@playwright/test';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { testExtension } from './extcopy.mjs';

const ROOT = path.resolve(import.meta.dirname, '..');
const HARNESS = path.join(ROOT, 'build', 'uiharness.exe');
const OUT = path.join(ROOT, 'test-output');
const UI = Number(process.env.SWIFTGET_PORT_EXT_UI);
const CATCH = Number(process.env.SWIFTGET_PORT_CATCH);
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
const NEWEST = JSON.parse(fs.readFileSync(path.join(ROOT, 'extension', 'manifest.json'), 'utf8')).version;

let harness, exited, ctx;

const info = async () => (await (await fetch(`http://127.0.0.1:${UI}/api/ExtensionInfo`, { method: 'POST', body: '[]' })).json()).result;

// An old copy of the extension in Chrome; updated = the new files are then put in its folder.
async function start(name, updated) {
  const work = path.join(OUT, name + '-' + Date.now());
  const ext = testExtension(work, CATCH);
  const mf = path.join(ext, 'manifest.json');
  const now = fs.readFileSync(mf, 'utf8');
  fs.writeFileSync(mf, now.replace(`"version": "${NEWEST}"`, '"version": "0.0.1"'));
  // The new files arrive once Chrome runs the old ones; only then SwiftGet is there to say so.
  ctx = await chromium.launchPersistentContext(path.join(work, 'chrome-profile'), {
    executablePath: chromium.executablePath(),
    args: [`--disable-extensions-except=${ext}`, `--load-extension=${ext}`],
  });
  if (!ctx.serviceWorkers().length) await ctx.waitForEvent('serviceworker');
  // "Developer mode" on, as for everyone who added the extension by hand (Chrome needs it after a reload).
  const p = await ctx.newPage();
  await p.goto('chrome://extensions');
  await p.locator('#devMode').click();
  await expect(p.locator('#devMode')).toHaveAttribute('aria-checked', 'true');
  await p.close();
  if (updated) fs.writeFileSync(mf, now);
  fs.mkdirSync(path.join(work, 'data'), { recursive: true }); // welcomed: no guide over the window
  fs.writeFileSync(path.join(work, 'data', 'settings.json'), JSON.stringify({ downloadDir: path.join(work, 'dl'), welcomed: true }));
  harness = spawn(HARNESS, ['-port', String(UI), '-catch', String(CATCH), '-data', path.join(work, 'data'), '-front', path.join(ROOT, 'frontend', 'dist')], { stdio: 'ignore' });
  exited = new Promise((r) => harness.once('exit', r));
  await expect.poll(() => info().then(() => true, () => false), { timeout: 15000 }).toBe(true);
}

test.afterEach(async () => {
  if (ctx) await ctx.close().catch(() => {});
  try { await fetch(`http://127.0.0.1:${UI}/quit`, { method: 'POST' }); } catch { /* gone */ }
  const h = harness; // this one, not the next test's
  if (h) await Promise.race([exited, sleep(20000).then(() => h.kill())]);
});

test('after an update the extension in Chrome becomes the new one by itself', async () => {
  await start('extupd', true);
  await expect.poll(async () => { const i = await info(); return i.connected ? i.version : ''; }, { timeout: 60000 }).toBe(NEWEST);
  expect((await info()).old).toBe(false);
});

test('an extension loaded from another folder stays connected, and the window says what to do', async () => {
  await start('extold', false);
  await expect.poll(async () => { const i = await info(); return i.connected && i.old ? i.version : ''; }, { timeout: 60000 }).toBe('0.0.1');
  await sleep(8000); // it reloaded once; it must come back and stay
  await expect.poll(async () => { const i = await info(); return i.connected && i.old; }, { timeout: 60000 }).toBe(true);
  for (let n = 0; n < 8; n++) { expect((await info()).connected).toBe(true); await sleep(500); }
  const page = await ctx.newPage();
  await page.goto(`http://127.0.0.1:${UI}/`);
  await page.click('#btnSettings');
  await page.click('#sp-chrome');
  await expect(page.locator('#extLive')).toContainText('still uses an older SwiftGet extension (0.0.1');
  await page.screenshot({ path: path.join(OUT, 'ext-old.png') });
});
