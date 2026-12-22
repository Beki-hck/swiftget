// SwiftGet extension, background part.
//
// When Chrome is about to save a file, this hands the link to SwiftGet
// (together with what the site needs to give the file: the page you were on,
// your login cookies for that site, and the file name Chrome chose) and
// cancels Chrome's own copy. If SwiftGet is not running, or catching is
// switched off in the popup, Chrome downloads the file as usual: you never
// lose a download.
//
// SwiftGet listens only on this computer (127.0.0.1). Keep PORTS the same as
// catcher.Ports in the SwiftGet app.

const PORTS = [7810, 17810, 27810];
const TIMEOUT_MS = 1500;
let knownPort = null; // where SwiftGet answered last time

async function prefs() {
  // "ports" is only set by the automatic tests, so they never touch a real SwiftGet.
  return chrome.storage.local.get({ enabled: true, ports: null, sent: 0 });
}

async function post(port, path, body, timeout) {
  const ctl = new AbortController();
  const timer = setTimeout(() => ctl.abort(), timeout || TIMEOUT_MS);
  try {
    const r = await fetch(`http://127.0.0.1:${port}${path}`, {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body || {}),
      signal: ctl.signal,
      credentials: 'omit',
      cache: 'no-store',
    });
    let j = {};
    try { j = await r.json(); } catch { /* not SwiftGet */ }
    return { status: r.status, ...j };
  } finally {
    clearTimeout(timer);
  }
}

// findSwiftGet returns the port SwiftGet answers on, or null if it is not running.
async function findSwiftGet() {
  const p = await prefs();
  const ports = Array.isArray(p.ports) && p.ports.length ? p.ports : PORTS;
  const order = knownPort && ports.includes(knownPort) ? [knownPort, ...ports.filter((x) => x !== knownPort)] : ports;
  for (const port of order) {
    try {
      const r = await post(port, '/hello');
      if (r.app === 'SwiftGet') { knownPort = port; return port; }
    } catch { /* nothing there */ }
  }
  knownPort = null;
  return null;
}

async function cookieHeader(url) {
  try {
    const list = await chrome.cookies.getAll({ url });
    return list.map((c) => `${c.name}=${c.value}`).join('; ');
  } catch {
    return '';
  }
}

function baseName(p) {
  if (!p) return '';
  const parts = String(p).split(/[\\/]/);
  return parts[parts.length - 1] || '';
}

// send hands one link to SwiftGet. Returns true if SwiftGet took it.
async function send(url, referrer, fileName, from) {
  const port = await findSwiftGet();
  if (!port) return false;
  const body = {
    url,
    referrer: /^https?:/i.test(referrer || '') ? referrer : '',
    cookie: await cookieHeader(url),
    userAgent: navigator.userAgent,
    fileName: fileName || '',
    from: /^https?:/i.test(from || '') ? from : '',
  };
  let r;
  try { r = await post(port, '/add', body); } catch { return false; }
  if (!r.id) return false;
  const p = await prefs();
  await chrome.storage.local.set({ sent: (p.sent || 0) + 1, lastSent: body.url });
  return true;
}

// Should this Chrome download go to SwiftGet?
function catchable(item) {
  const url = item.finalUrl || item.url || '';
  if (!/^https?:\/\//i.test(url)) return false; // blob:, data:, file: stay in Chrome
  if (item.incognito) return false; // private windows stay private
  if (item.byExtensionId === chrome.runtime.id) return false; // our own fallback download
  return true;
}

// A torrent: a magnet link, or a link to a .torrent file. SwiftGet opens its
// torrent box (the list of files with ticks). Returns true if SwiftGet took it.
async function sendTorrent(link) {
  const port = await findSwiftGet();
  if (!port) return false;
  const body = { link, cookie: /^https?:/i.test(link) ? await cookieHeader(link) : '' };
  let r;
  try { r = await post(port, '/torrent', body, 30000); } catch { return false; }
  return r.status === 200;
}

function isTorrentFile(item) {
  return /\.torrent$/i.test(baseName(item.filename) || '') || /bittorrent/i.test(item.mime || '');
}

// The page the download was clicked on. Chrome's own "referrer" is often only
// the site's front page; the tab in front is taken when it is that same site.
async function pageOf(item) {
  try {
    const [tab] = await chrome.tabs.query({ active: true, lastFocusedWindow: true });
    if (tab && !tab.incognito && new URL(tab.url).origin === new URL(item.referrer).origin) return tab.url;
  } catch { /* not known */ }
  return item.referrer || '';
}

async function handle(item) {
  const p = await prefs();
  if (!p.enabled || !catchable(item)) return false;
  const url = item.finalUrl || item.url;
  // A .torrent file opens SwiftGet's torrent box; if that fails, Chrome keeps it.
  const taken = isTorrentFile(item) ? await sendTorrent(url) : await send(url, item.referrer, baseName(item.filename), await pageOf(item));
  if (!taken) return false;
  try { await chrome.downloads.cancel(item.id); } catch { /* already gone */ }
  try { await chrome.downloads.erase({ id: item.id }); } catch { /* fine */ }
  return true;
}

// Chrome asks for a file name before it writes anything: the best moment to
// take the download over. If we do not take it, Chrome carries on.
chrome.downloads.onDeterminingFilename.addListener((item, suggest) => {
  // A file from a file host page SwiftGet opened (see hostpages.js) goes back
  // to that part; anything else is caught as usual.
  takeHostDownload(item).then((ours) => ours || handle(item))
    .then((taken) => { if (!taken) suggest(); }, () => suggest());
  return true; // we answer later
});

// Right-click menu on links, pictures, videos and sound.
function makeMenu() {
  chrome.contextMenus.removeAll(() => {
    chrome.contextMenus.create({
      id: 'swiftget-link',
      title: 'Download with SwiftGet',
      contexts: ['link', 'image', 'video', 'audio'],
    });
    chrome.contextMenus.create({
      id: 'swiftget-parts',
      title: 'Download all game parts with SwiftGet',
      contexts: ['page', 'selection'],
    });
    chrome.contextMenus.create({
      id: 'swiftget-grab',
      title: 'Save this page with SwiftGet',
      contexts: ['page', 'selection'],
    });
  });
}
chrome.runtime.onInstalled.addListener(makeMenu);
chrome.runtime.onStartup.addListener(makeMenu);

async function menuDownload(info, tab) {
  const url = info.linkUrl || info.srcUrl;
  if (url && /^magnet:\?/i.test(url)) return sendTorrent(url);
  if (!url || !/^https?:\/\//i.test(url)) return false;
  const referrer = info.pageUrl || (tab && tab.url) || '';
  if (await send(url, referrer, '')) return true;
  // SwiftGet is not running: let Chrome download it instead.
  await chrome.downloads.download({ url });
  return false;
}
chrome.contextMenus.onClicked.addListener((info, tab) => {
  if (info.menuItemId === 'swiftget-grab') grabTab(tab).then(showProblem);
  else if (info.menuItemId === 'swiftget-parts') grabTab(tab, 'parts').then(showProblem);
  else menuDownload(info, tab);
});

// The right-click menu has no window of its own: a problem shows as a "!" on
// the toolbar button, with the reason when you point at it.
function showProblem(r) {
  if (!r || r.ok) return;
  chrome.action.setBadgeBackgroundColor({ color: '#7fb8ff' });
  chrome.action.setBadgeText({ text: '!' });
  chrome.action.setTitle({ title: 'SwiftGet: ' + r.error });
  setTimeout(() => { chrome.action.setBadgeText({ text: '' }); chrome.action.setTitle({ title: 'SwiftGet' }); }, 15000);
}

// "Save this page" and "Download all game parts" (mode "parts"): send the page as Chrome shows it now (after its scripts
// ran, and while you are logged in) to SwiftGet, which shows what is on it.
async function grabTab(tab, mode) {
  if (!tab || !/^https?:\/\//i.test(tab.url || '')) return { ok: false, error: 'This only works on web pages.' };
  const port = await findSwiftGet();
  if (!port) return { ok: false, error: 'SwiftGet is not running. Start it, then try again.' };
  let page;
  try {
    const [res] = await chrome.scripting.executeScript({
      target: { tabId: tab.id },
      func: () => ({ html: document.documentElement.outerHTML, url: location.href, title: document.title }),
    });
    page = res && res.result;
  } catch (e) {
    return { ok: false, error: 'Chrome would not let SwiftGet read this page.' };
  }
  if (!page || !page.html) return { ok: false, error: 'The page was empty.' };
  const body = {
    url: page.url,
    title: page.title,
    html: page.html,
    cookie: tab.incognito ? '' : await cookieHeader(page.url),
    userAgent: navigator.userAgent,
    mode: mode || '',
  };
  let r;
  try { r = await post(port, '/grab', body, 20000); } catch { return { ok: false, error: 'SwiftGet did not answer.' }; }
  if (!r.id) return { ok: false, error: r.error || 'SwiftGet could not read the page.' };
  return { ok: true, id: r.id };
}

// ---------- The download button on videos (videobtn.js) ----------
//
// Many sites play a video from a list of small pieces (.m3u8 / .mpd) that
// the page fetches by itself. Chrome tells us the links a tab fetches; the
// video-looking ones are kept here (in memory, per tab, the last 20) and used
// only when you click the button on a video. Nothing is sent before that.

const streams = {}; // tabId -> [url, ...] newest last
const STREAM_EXT = /\.(m3u8|mpd|mp4|webm|m4v|mov|mkv|flv|m4a|mp3)(?:$|[?#])/i;
const STREAM_TYPE = /^(video\/|audio\/|application\/(vnd\.apple\.mpegurl|x-mpegurl|dash\+xml))/i;
const PIECE = /\.(ts|m4s|aac|vtt|webvtt)(?:$|[?#])|[?&](range|bytestart)=|\/range\/|seg-?\d+|segment\d+|frag(ment)?\d+/i;

function noteStream(tabId, url) {
  if (tabId < 0 || !/^https?:/i.test(url) || url.length > 4000 || PIECE.test(url)) return;
  const list = streams[tabId] || (streams[tabId] = []);
  const i = list.indexOf(url);
  if (i >= 0) list.splice(i, 1);
  list.push(url);
  if (list.length > 20) list.shift();
  chrome.storage.session.set({ ['streams' + tabId]: list }).catch(() => {});
}

async function streamsOf(tabId) {
  if (streams[tabId]) return streams[tabId];
  try { // the background part was asleep meanwhile
    const k = 'streams' + tabId;
    const got = await chrome.storage.session.get(k);
    return (streams[tabId] = got[k] || []);
  } catch { return []; }
}

function forgetStreams(tabId) {
  delete streams[tabId];
  chrome.storage.session.remove('streams' + tabId).catch(() => {});
}

if (chrome.webRequest) {
  chrome.webRequest.onHeadersReceived.addListener((d) => {
    if (d.statusCode >= 400) return;
    let type = '';
    for (const h of d.responseHeaders || []) if (h.name.toLowerCase() === 'content-type') type = h.value || '';
    if (STREAM_EXT.test(d.url) || STREAM_TYPE.test(type)) noteStream(d.tabId, d.url);
  }, { urls: ['http://*/*', 'https://*/*'], types: ['media', 'xmlhttprequest', 'other'] }, ['responseHeaders']);
}
chrome.tabs.onRemoved.addListener(forgetStreams);
chrome.tabs.onUpdated.addListener((tabId, info) => {
  if (info.status === 'loading' && info.url) forgetStreams(tabId); // a new page (not a new video on the same page)
});

async function cookiesFor(urls) {
  const out = [];
  for (const u of urls) {
    try { out.push(...(await chrome.cookies.getAll({ url: u }))); } catch { /* not a web page */ }
  }
  return out.map((c) => ({ domain: c.domain, path: c.path, secure: c.secure, hostOnly: c.hostOnly,
    expirationDate: c.expirationDate || 0, name: c.name, value: c.value }));
}

async function videoLook(msg, sender) {
  const tab = sender.tab || {};
  const port = await findSwiftGet();
  if (!port) return { ok: false, error: 'SwiftGet is not running. Start it, then click again.' };
  const page = msg.page || tab.url || '';
  const top = tab.url || page;
  const priv = !!tab.incognito; // private windows: no sign-in is passed on
  const body = {
    page, top,
    title: msg.title || tab.title || '',
    src: msg.src || '',
    streams: await streamsOf(tab.id),
    cookies: priv ? [] : await cookiesFor(page === top ? [page] : [page, top]),
    cookie: priv ? '' : await cookieHeader(page),
    userAgent: navigator.userAgent,
  };
  let r;
  try { r = await post(port, '/video/look', body, 150000); } catch { return { ok: false, error: 'SwiftGet did not answer in time. Try again.' }; }
  if (!r.token) return { ok: false, error: r.error || 'SwiftGet found no video here.' };
  return { ok: true, view: r };
}

async function videoCall(path, body) {
  const port = await findSwiftGet();
  if (!port) return { ok: false, error: 'SwiftGet is not running. Start it, then click again.' };
  let r;
  try { r = await post(port, path, body, 20000); } catch { return { ok: false, error: 'SwiftGet did not answer.' }; }
  if (r.status !== 200) return { ok: false, error: r.error || 'Something went wrong.' };
  return { ok: true, id: r.id };
}

// The tab the popup is about: the one in front (the tests name one).
async function tabFor(msg) {
  if (msg && Number.isInteger(msg.tabId)) return chrome.tabs.get(msg.tabId);
  const [tab] = await chrome.tabs.query({ active: true, lastFocusedWindow: true });
  return tab;
}

// The popup asks how things are.
chrome.runtime.onMessage.addListener((msg, _sender, reply) => {
  if (msg && msg.type === 'grab') {
    tabFor(msg).then((tab) => grabTab(tab, msg.mode)).then(reply, () => reply({ ok: false, error: 'Something went wrong.' }));
    return true;
  }
  if (msg && msg.type === 'videoLook') {
    videoLook(msg, _sender).then(reply, () => reply({ ok: false, error: 'Something went wrong.' }));
    return true;
  }
  if (msg && msg.type === 'videoAdd') {
    videoCall('/video/add', { token: msg.token, quality: msg.quality }).then(reply);
    return true;
  }
  if (msg && msg.type === 'videoBox') {
    videoCall('/video/box', { token: msg.token }).then(reply);
    return true;
  }
  if (msg && msg.type === 'magnet') {
    // A magnet link was clicked (magnets.js).
    const incognito = _sender && _sender.tab && _sender.tab.incognito;
    prefs().then((p) => (p.enabled && !incognito && /^magnet:\?/i.test(msg.link || '') ? sendTorrent(msg.link) : false))
      .then((ok) => reply({ ok: !!ok }), () => reply({ ok: false }));
    return true;
  }
  if (msg && msg.type === 'found') {
    tabFor(msg).then((tab) => foundOn(tab)).then(reply, () => reply({ items: [], total: 0 }));
    return true;
  }
  if (msg && msg.type === 'getFound') {
    tabFor(msg).then((tab) => getFound(msg.item, tab)).then((ok) => reply({ ok: !!ok }), () => reply({ ok: false }));
    return true;
  }
  if (msg && msg.type === 'show') {
    // "Open SwiftGet" in the popup: bring the window forward.
    findSwiftGet().then((port) => (port == null ? { ok: false } : post(port, '/show').then((r) => ({ ok: r.status === 200 }))))
      .then(reply, () => reply({ ok: false }));
    return true;
  }
  if (msg && msg.type === 'status') {
    Promise.all([findSwiftGet(), prefs()]).then(([port, p]) => {
      reply({ running: port != null, port, enabled: p.enabled, sent: p.sent || 0 });
    });
    return true;
  }
  return false;
});

// "On this page" in the popup: what can be downloaded on the page in front,
// read only when the popup opens (never by itself). The best few are shown.
const KINDS = [
  ['program', /\.(exe|msi|msix|appx|apk|dmg|deb|rpm)$/i],
  ['compressed', /\.(zip|rar|7z|tar|gz|tgz|xz|bz2|zst|iso|r\d\d|\d{3})$/i],
  ['music', /\.(mp3|flac|m4a|wav|ogg|opus|aac|wma)$/i],
  ['video', /\.(mp4|mkv|webm|avi|mov|m4v|wmv|ts)$/i],
  ['document', /\.(pdf|epub|mobi|docx?|xlsx?|pptx?|odt|csv)$/i],
  ['torrent', /\.torrent$/i],
];
const ORDER = ['page-video', 'program', 'compressed', 'music', 'video', 'document', 'torrent'];

// Runs inside the page (chrome.scripting): links to files and magnets.
function scanPage(kinds) {
  const re = kinds.map(([k, r]) => [k, new RegExp(r[0], r[1])]);
  const seen = new Set();
  const out = [];
  for (const a of document.querySelectorAll('a[href]')) {
    if (out.length >= 200) break;
    const href = a.href;
    const text = (a.textContent || a.title || '').replace(/\s+/g, ' ').trim().slice(0, 120);
    let kind = '', name = '';
    if (/^magnet:\?/i.test(href)) {
      kind = 'torrent';
      try { name = new URLSearchParams(href.slice(8)).get('dn') || ''; } catch { /* no name */ }
      name = name || text || 'Torrent';
    } else if (/^https?:/i.test(href)) {
      let file = '';
      try { file = decodeURIComponent(new URL(href).pathname.split('/').pop() || ''); } catch { continue; }
      for (const [k, r] of re) if (r.test(file)) { kind = k; break; }
      name = file;
    }
    if (!kind || seen.has(href)) continue;
    seen.add(href);
    out.push({ kind, url: href, name });
  }
  return { title: document.title || '', items: out };
}

function videoPage(url) {
  try {
    const u = new URL(url);
    const h = u.hostname.toLowerCase();
    if (h === 'youtu.be') return true;
    if (h === 'youtube.com' || h.endsWith('.youtube.com')) return u.pathname === '/watch' || /^\/(shorts|live|embed)\//.test(u.pathname);
  } catch { /* not a link */ }
  return false;
}

async function foundOn(tab) {
  if (!tab || !/^https?:\/\//i.test(tab.url || '')) return { items: [], total: 0 };
  let page = { title: tab.title || '', items: [] };
  try {
    const [r] = await chrome.scripting.executeScript({ target: { tabId: tab.id }, func: scanPage,
      args: [KINDS.map(([k, r]) => [k, [r.source, r.flags]])] });
    if (r && r.result) page = r.result;
  } catch { /* a page the browser keeps to itself */ }
  const items = page.items.map((x) => ({ ...x, site: hostOf(x.url) }));
  if (videoPage(tab.url) || (await streamsOf(tab.id)).length) {
    const title = (tab.title || page.title || 'Video').replace(/\s+-\s+YouTube$/i, '').replace(/^\(\d+\)\s+/, '');
    items.unshift({ kind: 'page-video', url: tab.url, name: title, site: hostOf(tab.url) });
  }
  items.sort((a, b) => ORDER.indexOf(a.kind) - ORDER.indexOf(b.kind)); // stable: page order within a kind
  return { items: items.slice(0, 4), total: items.length };
}

async function getFound(item, tab) {
  if (!item || typeof item.url !== 'string') return false;
  if (item.kind === 'page-video') {
    const port = await findSwiftGet();
    if (!port) return false;
    try { return (await post(port, '/video/open', { page: item.url })).status === 200; } catch { return false; }
  }
  if (item.kind === 'torrent' || /^magnet:\?/i.test(item.url)) return sendTorrent(item.url);
  if (!/^https?:\/\//i.test(item.url)) return false;
  return send(item.url, (tab && tab.url) || '', '');
}

// For the automatic tests (they call these from the test robot).
importScripts('hostpages.js'); // going through file host pages (before the line below, which uses it)
self.swiftget = { send, sendTorrent, menuDownload, findSwiftGet, handle, grabTab, connectLive, hp, own, streamsOf, videoLook, foundOn, getFound };
