// SwiftGet extension, the little window under the toolbar button: is SwiftGet
// there, what can be downloaded on this page (the best 4), two switches, and
// "Open SwiftGet". Saving a page and game parts are on the right-click menu
// (and in SwiftGet's own More menu).
const $ = (id) => document.getElementById(id);

function show(s) {
  const st = $('status');
  st.classList.toggle('on', s.running && s.enabled);
  st.classList.toggle('off', !(s.running && s.enabled));
  $('stTitle').textContent = !s.running ? 'Not running' : !s.enabled ? 'Switched off' : 'Connected';
  const note = $('note');
  note.hidden = s.running && s.enabled;
  note.textContent = !s.running ? 'Start SwiftGet to catch downloads. Until then the browser downloads files itself.'
    : 'The browser downloads files itself until you switch catching back on.';
  $('enabled').checked = s.enabled;
  $('open').disabled = !s.running;
  $('count').textContent = s.sent === 1 ? '1 sent to SwiftGet' : s.sent + ' sent to SwiftGet';
  requestAnimationFrame(() => document.body.classList.add('ready')); // slide only when clicked, not on opening
  if (s.running && !found.asked) { found.asked = true; listFound(); }
  if (!s.running) $('found').hidden = true;
}

// ---------- On this page ----------
const found = { asked: false };
// The page in front; the automatic tests open this popup as a tab and name the page's tab (?tab=).
const forTab = Number(new URLSearchParams(location.search).get('tab')) || undefined;
const WORDS = { 'page-video': 'Video · choose quality', program: 'Program', compressed: 'Compressed', music: 'Music', video: 'Video', document: 'Document', torrent: 'Torrent' };
const ICON = { 'page-video': 'video', program: 'program', compressed: 'compressed', music: 'music', video: 'video', document: 'document', torrent: 'torrent' };
const svg = (id) => {
  const s = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
  const u = document.createElementNS('http://www.w3.org/2000/svg', 'use');
  u.setAttribute('href', '#i-' + id);
  s.append(u);
  return s;
};
const el = (tag, cls, text) => { const e = document.createElement(tag); if (cls) e.className = cls; if (text != null) e.textContent = text; return e; };

function listFound() {
  chrome.runtime.sendMessage({ type: 'found', tabId: forTab }, (r) => {
    const box = $('found');
    box.replaceChildren();
    const items = (r && r.items) || [];
    if (!items.length) {
      const e = el('div', 'empty');
      const t = el('span', 'ty'); t.append(svg('down'));
      e.append(t, el('span', '', 'Nothing to download on this page'));
      box.append(e);
      box.hidden = false;
      return;
    }
    const h = el('h2');
    h.append(el('span', '', 'On this page'));
    box.append(h);
    for (const it of items) {
      const row = el('div', 'item');
      const t = el('span', 'ty'); t.append(svg(ICON[it.kind] || 'down'));
      const tx = el('span', 'tx');
      tx.append(el('b', '', it.name), el('span', '', WORDS[it.kind] + (it.kind !== 'page-video' && it.site ? ' · ' + it.site : '')));
      tx.title = it.name;
      const get = el('button', 'get');
      get.type = 'button';
      get.setAttribute('aria-label', (it.kind === 'page-video' ? 'Download the video ' : 'Download ') + it.name);
      get.append(svg('down'));
      get.addEventListener('click', () => {
        get.disabled = true;
        chrome.runtime.sendMessage({ type: 'getFound', item: it, tabId: forTab }, (res) => {
          const ok = res && res.ok;
          get.classList.add(ok ? 'done' : 'bad');
          get.replaceChildren(svg(ok ? 'check' : 'down'));
          get.setAttribute('aria-label', ok ? 'Sent to SwiftGet' : 'Could not send it. SwiftGet may be closed.');
          get.title = get.getAttribute('aria-label');
          if (!ok) get.disabled = false;
          refresh();
        });
      });
      row.append(t, tx, get);
      box.append(row);
    }
    const rest = (r.total || 0) - items.length;
    if (rest > 0) {
      const more = el('button', 'more', 'and ' + rest + ' more in SwiftGet ›');
      more.type = 'button';
      more.id = 'more';
      more.addEventListener('click', () => chrome.runtime.sendMessage({ type: 'grab', mode: '', tabId: forTab }, (res) => { if (res && res.ok) window.close(); }));
      box.append(more);
    }
    box.hidden = false;
  });
}

function refresh() {
  chrome.runtime.sendMessage({ type: 'status' }, (s) => { if (s) show(s); });
}

$('enabled').addEventListener('change', async (e) => {
  await chrome.storage.local.set({ enabled: e.target.checked });
  refresh();
});

chrome.storage.local.get({ videoButton: true }).then((p) => { $('videoButton').checked = p.videoButton; });
$('videoButton').addEventListener('change', (e) => chrome.storage.local.set({ videoButton: e.target.checked }));

$('open').addEventListener('click', () => {
  chrome.runtime.sendMessage({ type: 'show' }, (r) => {
    if (r && r.ok) window.close();
    else refresh();
  });
});

refresh();
