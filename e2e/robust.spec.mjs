// Speed and crashes: a long list stays quick and quiet, a hidden window is
// left alone, and after a crash or a damaged saved file the window says so.
import { test, expect, chromium } from '@playwright/test';
import { spawn } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';

const ROOT = path.resolve(import.meta.dirname, '..');
const HARNESS = path.join(ROOT, 'build', 'uiharness.exe');
const OUT = path.join(ROOT, 'test-output');
const UI = Number(process.env.SWIFTGET_PORT_ROBUST_UI); // chosen in playwright.config
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));
let browser;
const pageErrors = [];

test.beforeAll(async () => { browser = await chromium.launch(); });
test.afterAll(async () => { await browser.close(); });
test.afterEach(() => { expect(pageErrors, 'script errors in the window').toEqual([]); pageErrors.length = 0; });

function dataDir(name, list, extra = {}) {
  const d = path.join(OUT, 'robust-' + name + '-' + Date.now(), 'data');
  fs.mkdirSync(d, { recursive: true });
  fs.writeFileSync(path.join(d, 'settings.json'), JSON.stringify({ downloadDir: path.join(d, '..', 'dl'), welcomed: true, askWhere: false, scanFiles: false, maxActive: 3 }));
  if (list) fs.writeFileSync(path.join(d, 'downloads.json'), JSON.stringify({ downloads: list }));
  for (const [f, body] of Object.entries(extra)) fs.writeFileSync(path.join(d, f), body);
  return d;
}

function longList(n) {
  const kinds = [['mp4', 'Videos'], ['mp3', 'Music'], ['pdf', 'Documents'], ['zip', 'Compressed'], ['exe', 'Programs'], ['jpg', 'Pictures']];
  const L = [];
  for (let i = 0; i < n; i++) {
    const [ext, k] = kinds[i % 6];
    const id = 'd' + String(i).padStart(5, '0');
    L.push({ id, url: `http://127.0.0.1:1/f/${i}.${ext}`, fileName: `File number ${i}.${ext}`, dir: 'D:\\Downloads\\' + k, size: 1000 + i, status: 'done',
      added: new Date(Date.UTC(2026, 11, 21, 9) - i * 60000).toISOString(), finished: new Date(Date.UTC(2026, 11, 21, 9) - i * 60000 + 30000).toISOString(),
      savedAs: `D:\\Downloads\\${k}\\${i}.${ext}`, scan: 'clean' });
  }
  for (let p = 0; p < 57; p++) L.push({ id: 'g' + p, url: 'http://127.0.0.1:1/part' + p, fileName: `Tea.Quest.part${p + 1}.rar`, dir: 'D:\\Downloads\\Games', size: -1, status: 'paused', set: 'Tea Quest', added: '2026-12-21T09:00:00Z' });
  return L;
}

async function launch(data, args = []) {
  const proc = spawn(HARNESS, ['-port', String(UI), '-data', data, '-front', path.join(ROOT, 'frontend', 'dist'), ...args], { stdio: 'ignore' });
  const exited = new Promise((r) => proc.once('exit', r));
  for (const end = Date.now() + 15000; Date.now() < end; await sleep(100)) {
    try { if ((await fetch(`http://127.0.0.1:${UI}/style.css`)).ok) break; } catch { /* not up yet */ }
  }
  const page = await browser.newPage({ viewport: { width: 1180, height: 760 } });
  page.on('pageerror', (e) => pageErrors.push(String(e)));
  page.on('console', (m) => { if (m.type() === 'error') pageErrors.push(m.text()); });
  return { proc, exited, page };
}
async function close(a) {
  await a.page.close().catch(() => {});
  try { await fetch(`http://127.0.0.1:${UI}/quit`, { method: 'POST' }); } catch { /* gone */ }
  if (await Promise.race([a.exited.then(() => 'closed'), sleep(20000).then(() => 'timeout')]) === 'timeout') a.proc.kill();
}
// How many times the window redrew (render) from now on.
const countRenders = (page) => page.evaluate(() => window.eval(`(() => { if (!window.__renders) { window.__renders = 0; const o = render; render = function (q) { window.__renders++; return o(q); }; } window.__renders = 0; })()`));
const renders = (page) => page.evaluate(() => window.__renders);

test('A long list (3,000 downloads) opens quickly, stays quiet, and only changes what changed', async () => {
  const a = await launch(dataDir('long', longList(3000)));
  const { page } = a;
  const t0 = Date.now();
  await page.goto(`http://127.0.0.1:${UI}/`);
  await expect.poll(() => page.locator('#qlist .qi').count(), { timeout: 15000 }).toBe(3058); // 3,000 + the group row + its 57 parts (folded)
  const opened = Date.now() - t0;
  console.log(`  3,000 downloads shown ${opened} ms after opening the window`);
  expect(opened, 'time to show 3,000 downloads').toBeLessThan(8000);
  await sleep(1000);
  // Nothing changes: no row is touched, and each update is tiny.
  const quiet = await page.evaluate(async () => {
    const n = [];
    const mo = new MutationObserver((l) => { for (const m of l) n.push(m.type + ' ' + (m.attributeName || '') + ' on ' + (m.target.className || m.target.nodeName) + ' ' + (m.target.dataset ? JSON.stringify(m.target.dataset) : '')); });
    mo.observe(document.querySelector('#qlist'), { subtree: true, childList: true, attributes: true, characterData: true });
    const sizes = [];
    const es = new EventSource('/events'); // a second window: its first update has everything
    es.addEventListener('snapshot', (e) => sizes.push(e.data.length));
    await new Promise((r) => setTimeout(r, 3000));
    es.close(); mo.disconnect();
    return { mutations: n, sizes };
  });
  console.log(`  updates: first ${quiet.sizes[0]} bytes, then ${quiet.sizes.slice(1).join(', ')} bytes`);
  expect(quiet.mutations, 'rows touched while nothing changed').toEqual([]);
  expect(quiet.sizes[0], 'the first update has every download').toBeGreaterThan(500000);
  expect(quiet.sizes.length).toBeGreaterThan(3);
  for (const s of quiet.sizes.slice(1)) expect(s, 'an update when nothing changed').toBeLessThan(3000);
  // One is removed: only its row goes.
  await page.evaluate(() => window.go.bridge.App.Remove('d00005', false));
  await expect(page.locator('#qlist .qi[data-id="d00005"]')).toHaveCount(0);
  await expect(page.locator('#qlist .qi')).toHaveCount(3057);
  // A missed update: the window asks for everything and ends up right.
  await page.evaluate(() => window.go.bridge.App.Remove('d00006', false));
  await page.evaluate(() => window.eval('known.seq -= 3'));
  await expect(page.locator('#qlist .qi')).toHaveCount(3056);
  await sleep(1500);
  const same = await page.evaluate(async () => {
    const s = await window.go.bridge.App.Snapshot();
    return window.eval('snap.downloads.map((v) => v.id).join()') === s.downloads.map((v) => v.id).join();
  });
  expect(same, 'the window\'s list matches SwiftGet\'s after a missed update').toBe(true);
  // A click shows the details at once.
  const t1 = Date.now();
  await page.evaluate(() => document.querySelector('#qlist .qi[data-id="d00010"]').click());
  await expect(page.locator('#dName')).toHaveText('File number 10.exe');
  console.log(`  details shown ${Date.now() - t1} ms after a click`);
  // Hidden (by the clock or minimised): no redraws; shown again: at once.
  await countRenders(page);
  await page.evaluate(() => window.go.bridge.App.Watching(false));
  await sleep(300);
  await countRenders(page);
  await sleep(2500);
  expect(await renders(page), 'redraws of a hidden window in 2.5 s').toBe(0);
  await page.evaluate(() => window.go.bridge.App.Watching(true));
  await expect.poll(() => renders(page), { timeout: 1000 }).toBeGreaterThan(0);
  await page.screenshot({ path: path.join(OUT, '57-long-list.png') });
  await close(a);
});

const spillsInBar = () => [...document.querySelectorAll('#startBar, #startBar *')].filter((e) => e.clientWidth > 0 && e.scrollWidth > e.clientWidth + 1).map((e) => e.id || e.className);

test('After a crash: SwiftGet says it started again by itself, and the report opens', async () => {
  const a = await launch(dataDir('crash1', longList(3)), ['-restarted', '1']);
  const { page } = a;
  await page.goto(`http://127.0.0.1:${UI}/`);
  await expect(page.locator('#startBar')).toBeVisible();
  await expect(page.locator('#startText')).toHaveText('SwiftGet closed because of an error and started again by itself. Your downloads carry on where they stopped.');
  for (const [w, h] of [[900, 600], [1180, 760]]) {
    await page.setViewportSize({ width: w, height: h });
    expect(await page.evaluate(spillsInBar), `bar at ${w}x${h}`).toEqual([]);
  }
  await page.screenshot({ path: path.join(OUT, '58-restarted.png') });
  await page.click('#startReport');
  await expect.poll(async () => JSON.stringify(await (await fetch(`http://127.0.0.1:${UI}/opened`)).json())).toContain('(report) ');
  await page.click('#startNo');
  await expect(page.locator('#startBar')).toBeHidden();
  await close(a);
});

test('Crashed twice in a row: it starts again with every download paused, and says so', async () => {
  const list = longList(2);
  list.push({ id: 'w1', url: 'http://127.0.0.1:1/w.bin', fileName: 'w.bin', dir: 'D:\\Downloads', size: 100, status: 'waiting', added: '2026-12-21T09:00:00Z' });
  const a = await launch(dataDir('crash2', list), ['-restarted', '2']);
  const { page } = a;
  await page.goto(`http://127.0.0.1:${UI}/`);
  await expect(page.locator('#startText')).toContainText('started again with every download paused');
  const st = await page.evaluate(async () => (await window.go.bridge.App.Snapshot()).downloads.find((v) => v.id === 'w1').status);
  expect(st).toBe('paused');
  await close(a);
});

test('A damaged list: the copy from a moment before is used, and the window says so', async () => {
  const good = JSON.stringify({ downloads: longList(4) });
  const a = await launch(dataDir('damaged', null, { 'downloads.json': '\u0000'.repeat(400), 'downloads.json.bak': good }));
  const { page } = a;
  await page.goto(`http://127.0.0.1:${UI}/`);
  await expect(page.locator('#qlist .qi[data-id="d00003"]')).toHaveCount(1);
  await expect(page.locator('#startText')).toHaveText('Your list file was damaged, so SwiftGet used its copy from a moment before.');
  await expect(page.locator('#startReport')).toBeHidden();
  await close(a);
});
