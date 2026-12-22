// SwiftGet extension: going through file host pages for SwiftGet.
//
// SwiftGet keeps a live line open to the extension (a WebSocket to
// 127.0.0.1). When a game in 57 parts is downloaded, SwiftGet asks for the
// parts' pages a few at a time: each one opens in a background tab of your
// Chrome (so your logins, and any check that you are a person, work as
// usual), runner.js waits and presses the free download buttons, and the file
// Chrome is about to save is taken over: its real link goes back to SwiftGet,
// which downloads it, and the tab closes. Loaded by background.js.

const hp = {
  ws: null,
  jobs: new Map(), // job id -> { id, page, name, host, tabId, popups: Set }
  connecting: false,
  creating: 0, // host pages being opened right now
  pages: new Set(), // tabs that are host pages (also right after they open)
};

function liveSend(m) {
  if (hp.ws && hp.ws.readyState === 1) hp.ws.send(JSON.stringify(m));
}

async function connectLive() {
  if (hp.connecting || (hp.ws && hp.ws.readyState <= 1)) return;
  hp.connecting = true;
  try {
    const p = await prefs();
    if (!p.enabled) return;
    const port = await findSwiftGet();
    if (!port) return;
    const ws = new WebSocket(`ws://127.0.0.1:${port}/live`);
    hp.ws = ws;
    ws.onopen = () => liveSend({ type: 'hello', version: chrome.runtime.getManifest().version });
    ws.onmessage = (e) => { let m; try { m = JSON.parse(e.data); } catch { return; } onLive(m); };
    ws.onclose = () => {
      if (hp.ws === ws) hp.ws = null;
      for (const id of [...hp.jobs.keys()]) endJob(id); // SwiftGet offers them again later
      setTimeout(connectLive, 5000);
    };
  } catch { /* try again on the next alarm */ } finally {
    hp.connecting = false;
  }
}

function hostOf(u) { try { return new URL(u).hostname.replace(/^www\./, '').toLowerCase(); } catch { return ''; } }
function simple(n) { return String(n || '').toLowerCase().replace(/[^a-z0-9]+/g, ''); }

// SwiftGet was updated and brought a newer extension: load it from the folder
// again (the same as pressing Reload in chrome://extensions). Tried once for
// each version: when Chrome loaded this from some other folder, nothing newer
// is there and the window says what to do.
async function takeNewer(version) {
  const s = await chrome.storage.local.get({ tookVersion: '' });
  if (!version || s.tookVersion === version) return;
  await chrome.storage.local.set({ tookVersion: version });
  const go = () => { if (hp.jobs.size) setTimeout(go, 5000); else chrome.runtime.reload(); };
  go();
}

async function onLive(m) {
  if (m.type === 'ping') { liveSend({ type: 'pong' }); return; }
  if (m.type === 'reload') { takeNewer(m.version); return; }
  if (m.type === 'cancel') { endJob(m.job); return; }
  if (m.type === 'cookies') { giveYouTubeSignIn(m); return; }
  if (m.type !== 'resolve' || !m.job || !/^https?:\/\//i.test(m.page || '')) return;
  if (hp.jobs.has(m.job)) return;
  const job = { id: m.job, page: m.page, name: m.name || '', host: hostOf(m.page), tabId: null, popups: new Set(), pressed: [] };
  hp.jobs.set(job.id, job);
  try {
    const tab = await openPage(m.page);
    job.tabId = tab.id;
    markOurs(tab.id);
    liveSend({ type: 'note', job: job.id, text: 'Opened the page in Chrome (a tab in the background)…' });
  } catch (e) {
    hp.jobs.delete(job.id);
    liveSend({ type: 'failed', job: job.id, again: true, wait: 30, text: 'Chrome could not open the page.' });
  }
}

// SwiftGet may start Chrome by itself, without a window (parts wait while you
// are away). Then the pages open in one minimized window of our own, which
// closes again when there is nothing left to do. With your own Chrome window
// open, they are background tabs there, as before.
const own = { windowId: null, closeTimer: null };
async function ownWindow() {
  if (own.windowId == null) {
    const s = await chrome.storage.session.get('ownWindow').catch(() => ({}));
    own.windowId = s.ownWindow ?? null;
  }
  if (own.windowId == null) return null;
  try { return await chrome.windows.get(own.windowId); } catch { own.windowId = null; return null; }
}
// One at a time: three pages arriving together must not make three windows.
let opening = Promise.resolve();
function openPage(url) {
  const p = opening.then(async () => {
    hp.creating++;
    try { const t = await openPageNow(url); hp.pages.add(t.id); return t; } finally { setTimeout(() => { hp.creating--; }, 300); }
  });
  opening = p.catch(() => {});
  return p;
}
async function openPageNow(url) {
  clearTimeout(own.closeTimer);
  const mine = await ownWindow();
  if (mine) return chrome.tabs.create({ windowId: mine.id, url, active: false });
  const wins = (await chrome.windows.getAll({ windowTypes: ['normal'] })).filter((w) => !w.incognito);
  if (wins.length) return chrome.tabs.create({ url, active: false });
  const w = await chrome.windows.create({ url: [chrome.runtime.getURL('working.html'), url], state: 'minimized', focused: false });
  own.windowId = w.id;
  own.shown = false;
  // Both tabs are ours. (working.html was sometimes taken for an ad of the first
  // page and closed; then the window went with the last page and came back in sight.)
  for (const t of w.tabs) hp.pages.add(t.id);
  chrome.storage.session.set({ ownWindow: w.id }).catch(() => {});
  // Chrome sometimes shows a new window anyway: minimize it once more.
  if (w.state !== 'minimized') await chrome.windows.update(w.id, { state: 'minimized' }).catch(() => {});
  for (const ms of [300, 1000, 2500]) {
    setTimeout(() => chrome.windows.get(w.id).then((x) => x.state !== 'minimized' && !own.shown
      && chrome.windows.update(w.id, { state: 'minimized' })).catch(() => {}), ms);
  }
  return w.tabs[w.tabs.length - 1];
}
// Nothing left for a while: our own window goes (Chrome may then close too;
// SwiftGet starts it again when more parts wait).
function closeOwnSoon() {
  clearTimeout(own.closeTimer);
  own.closeTimer = setTimeout(async () => {
    if (hp.jobs.size) return;
    const mine = await ownWindow();
    if (mine) { own.windowId = null; chrome.storage.session.remove('ownWindow').catch(() => {}); chrome.windows.remove(mine.id).catch(() => {}); }
  }, 2 * 60 * 1000);
}

function jobOfTab(tabId) {
  for (const j of hp.jobs.values()) if (j.tabId === tabId) return j;
  return null;
}

function endJob(id) {
  const j = hp.jobs.get(id);
  if (!j) return;
  hp.jobs.delete(id);
  if (j.tabId != null) chrome.tabs.remove(j.tabId).catch(() => {});
  for (const t of j.popups) chrome.tabs.remove(t).catch(() => {});
  if (!hp.jobs.size) closeOwnSoon();
}

// The page finished loading (also after each "Continue"): stop its pop-ups
// (ads) and start the runner.
chrome.tabs.onUpdated.addListener((tabId, info) => {
  if (info.status !== 'complete' || !jobOfTab(tabId)) return;
  chrome.scripting.executeScript({ target: { tabId }, world: 'MAIN', func: () => { window.open = () => null; } }).catch(() => {});
  chrome.scripting.executeScript({ target: { tabId }, files: ['runner.js'] }).catch(() => {});
});

// Pop-ups that still open from a host page (ads): closed after a moment (a
// moment, so a download that opens in a new tab still starts). Chrome
// sometimes fills in which tab opened it only a little later.
// Ad links that open a new tab with no way back ("noopener") do not name the
// host page as their opener: a tab that appears in the same window just after a button was pressed on a
// host page counts as that page's pop-up too. Tabs SwiftGet opened (and their
// pop-ups) are remembered for 10 minutes, so an ad opened just as a job ended,
// or opened by another ad, is closed as well.
const lastPress = { at: 0, tabId: null, windowId: null };
const ours = new Map(); // tab id -> when (host page tabs and their pop-ups)
function markOurs(tabId) {
  const now = Date.now();
  ours.set(tabId, now);
  for (const [t, at] of ours) if (now - at > 10 * 60 * 1000) ours.delete(t);
}
function popupOf(tab) {
  const fromJob = tab.openerTabId != null && jobOfTab(tab.openerTabId);
  const fromOurs = tab.openerTabId != null && ours.has(tab.openerTabId);
  // (Chrome names the tab in front as the "opener" of such an ad, not the host page.)
  const justPressed = Date.now() - lastPress.at < 1500 && tab.windowId === lastPress.windowId;
  if (!fromJob && !fromOurs && !justPressed) return;
  if (ours.has(tab.id) && !jobOfTab(tab.id)) return; // already closing
  if (jobOfTab(tab.id) || hp.pages.has(tab.id) || hp.creating) return; // a host page itself (or being opened now)
  markOurs(tab.id);
  const j = fromJob || jobOfTab(lastPress.tabId);
  if (j) j.popups.add(tab.id);
  setTimeout(() => {
    if (j) j.popups.delete(tab.id);
    if (!jobOfTab(tab.id) && !hp.pages.has(tab.id)) chrome.tabs.remove(tab.id).catch(() => {}); // never a host page itself
  }, 3000);
}
chrome.tabs.onCreated.addListener((tab) => {
  if (!hp.jobs.size && !ours.size) return;
  popupOf(tab);
  setTimeout(() => chrome.tabs.get(tab.id).then(popupOf, () => {}), 300);
});

// The tab was closed by you: SwiftGet tries again later.
chrome.tabs.onRemoved.addListener((tabId) => {
  hp.pages.delete(tabId);
  const j = jobOfTab(tabId);
  if (!j) return;
  hp.jobs.delete(j.id);
  if (!hp.jobs.size) closeOwnSoon();
  liveSend({ type: 'failed', job: j.id, again: true, wait: 60, text: 'The tab was closed; SwiftGet tries again in a minute.' });
});

// What runner.js says about its page.
chrome.runtime.onMessage.addListener((msg, sender) => {
  if (!msg || msg.type !== 'hostpage' || !sender.tab) return false;
  const j = jobOfTab(sender.tab.id);
  if (!j) return false;
  if (msg.kind === 'note') liveSend({ type: 'note', job: j.id, text: msg.text });
  if (msg.kind === 'pressed') Object.assign(lastPress, { at: Date.now(), tabId: sender.tab.id, windowId: sender.tab.windowId });
  if (msg.kind === 'pressed' && msg.sig && j.pressed.length < 20) j.pressed.push({ host: hostOf(sender.tab.url), sig: msg.sig });
  if (msg.kind === 'needYou') {
    own.shown = true; // you have something to do there: the window stays in sight
    chrome.tabs.update(sender.tab.id, { active: true }).catch(() => {});
    chrome.windows.get(sender.tab.windowId).then((w) => chrome.windows.update(w.id,
      w.state === 'minimized' ? { state: 'normal', focused: true } : { focused: true })).catch(() => {});
    liveSend({ type: 'needYou', job: j.id, text: msg.text });
  }
  if (msg.kind === 'failed') {
    liveSend({ type: 'failed', job: j.id, again: !!msg.again, wait: msg.wait || 0, text: msg.text });
    endJob(j.id);
  }
  return false;
});

// A download Chrome is about to save: is it the file of one of our pages?
// Matched by its name, else by the host of the page it came from.
function jobForDownload(item) {
  if (!hp.jobs.size) return null;
  const name = simple(baseName(item.filename));
  const from = [hostOf(item.referrer), hostOf(item.url), hostOf(item.finalUrl)];
  let byHost = null;
  for (const j of hp.jobs.values()) {
    if (j.name && name && simple(j.name) === name) return j;
    if (!byHost && from.includes(j.host)) byHost = j;
  }
  return byHost;
}

// Hands the real link to SwiftGet. Returns true when the download was ours.
async function takeHostDownload(item) {
  const j = jobForDownload(item);
  if (!j) return false;
  const url = item.finalUrl || item.url;
  hp.jobs.delete(j.id);
  try { await chrome.downloads.cancel(item.id); } catch { /* gone */ }
  try { await chrome.downloads.erase({ id: item.id }); } catch { /* fine */ }
  liveSend({
    type: 'link', job: j.id, url,
    referrer: /^https?:/i.test(item.referrer || '') ? item.referrer : j.page,
    cookie: await cookieHeader(url),
    userAgent: navigator.userAgent,
    fileName: baseName(item.filename),
  });
  if (j.tabId != null) chrome.tabs.remove(j.tabId).catch(() => {});
  for (const t of j.popups) chrome.tabs.remove(t).catch(() => {});
  if (!hp.jobs.size) closeOwnSoon();
  learnButtons(j.pressed);
  return true;
}

// The file came: the buttons pressed on the way (by the runner or shown by
// you) are remembered for their sites, the newest first, 8 per site at most.
let learning = Promise.resolve();
function learnButtons(pressed) {
  if (!pressed.length) return;
  learning = learning.then(async () => {
    const s = await chrome.storage.local.get('learned');
    const all = s.learned || {};
    for (const { host, sig } of pressed) {
      if (!host) continue;
      const key = (x) => [x.tag, x.id, x.cls, x.text].join('|'); // (storage gives keys back in another order)
      const list = (all[host] || []).filter((x) => key(x) !== key(sig));
      all[host] = [sig, ...list].slice(0, 8);
    }
    const hosts = Object.keys(all);
    for (const h of hosts.slice(0, Math.max(0, hosts.length - 200))) delete all[h]; // 200 sites at most
    await chrome.storage.local.set({ learned: all });
  }).catch(() => {});
}

// Keep the line up: now, when Chrome starts, and every 30 s if it dropped.
chrome.alarms.create('swiftget-live', { periodInMinutes: 0.5 });
chrome.alarms.onAlarm.addListener((a) => { if (a.name === 'swiftget-live') connectLive(); });
chrome.runtime.onStartup.addListener(connectLive);
connectLive();

// YouTube asked SwiftGet to confirm it is not a robot: SwiftGet asks for this
// browser's YouTube sign-in, for that one video (only youtube.com cookies, and
// only while catching is on; never from private windows' cookie store).
async function giveYouTubeSignIn(m) {
  let host = '';
  try { host = new URL(m.url).hostname.toLowerCase(); } catch { /* not a link */ }
  const yt = host === 'youtu.be' || host === 'youtube.com' || host.endsWith('.youtube.com');
  const p = await chrome.storage.local.get({ enabled: true });
  const list = yt && p.enabled ? (await cookiesFor(['https://www.youtube.com/'])).filter((c) => /(^|\.)youtube\.com$/i.test(c.domain.replace(/^\./, ''))) : [];
  liveSend({ type: 'cookies', job: m.job, text: JSON.stringify(list) });
}
