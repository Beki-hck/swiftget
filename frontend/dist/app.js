'use strict';
// SwiftGet window. Talks to the Go engine through window.go.bridge.App
// (methods) and window.runtime.EventsOn('snapshot') (updates twice a second).

const $ = (s) => document.querySelector(s);
const api = () => window.go.bridge.App;

let snap = { downloads: [], history: [], totalSpeed: 0, running: 0, waiting: 0, today: 0 };
let selected = null;
// Picked rows (keys: download ids and "g:<group>") for acting on many at once.
const picked = new Set();
let pickAnchor = null;
let filter = 'all';

// ---------- formatting ----------
function fmtSize(n) {
  if (n == null || n < 0) return 'unknown size';
  if (n < 1024) return n + ' bytes';
  const u = ['KB', 'MB', 'GB', 'TB'];
  let v = n / 1024, i = 0;
  while (v >= 1024 && i < u.length - 1) { v /= 1024; i++; }
  return (i === 0 || v >= 100 ? v.toFixed(0) : v.toFixed(1)) + ' ' + u[i];
}
function speedParts(b) {
  if (!b || b < 1024) return ['0', 'KB/s'];
  if (b < 1048576) return [(b / 1024).toFixed(0), 'KB/s'];
  return [(b / 1048576).toFixed(1), 'MB/s'];
}
function fmtSpeed(b) { const p = speedParts(b); return p[0] + ' ' + p[1]; }
function fmtEta(s) {
  if (s == null || s < 0) return '';
  if (s < 60) return 'less than a minute left';
  if (s < 3600) return 'about ' + Math.round(s / 60) + ' min left';
  const h = Math.floor(s / 3600), m = Math.round((s % 3600) / 60);
  return 'about ' + h + ' h ' + m + ' min left';
}
function fmtTime(t) {
  if (!t || t.startsWith('0001')) return '';
  const d = new Date(t);
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' }) + ', ' +
    d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' });
}
function pct(v) { return v.size > 0 ? Math.min(100, (v.downloaded / v.size) * 100) : (v.status === 'done' ? 100 : 0); }
function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
}

// ---------- status words ----------
function queueStatus(v) {
  switch (v.status) {
    case 'running': return [v.speed > 0 ? fmtSpeed(v.speed) : v.torrent ? (v.torrent.peers ? 'Waiting for pieces' : 'Finding people') : 'Connecting', v.speed > 0 ? 'run' : ''];
    case 'asking': return ['Choose folder', 'ask'];
    case 'waiting': return ['Waiting', ''];
    case 'link': return ['Getting link', ''];
    case 'paused': return ['Paused', ''];
    case 'checking': return ['Checking', ''];
    case 'done': return [fmtSize(v.size), 'done'];
    case 'error': return ['Problem', 'problem'];
  }
  return [v.status, ''];
}
function inFilter(v) {
  if (filter === 'active') return v.status === 'asking' || v.status === 'link' || v.status === 'running' || v.status === 'waiting' || v.status === 'checking' || v.status === 'paused';
  if (filter === 'done') return v.status === 'done';
  if (filter === 'problem') return v.status === 'error' || v.scan === 'threat';
  return true;
}

// ---------- top: speed + graph ----------
function renderTop() {
  const p = speedParts(snap.totalSpeed);
  $('#bigNum').textContent = p[0];
  $('#bigUnit').textContent = p[1];
  const n = snap.running;
  let lab = n === 0 ? 'Nothing downloading' : 'All downloads together, right now';
  if (snap.speedLimit > 0) lab += ' · limit ' + fmtSpeed(snap.speedLimit);
  if (snap.schedule && snap.outside && snap.waiting > 0) {
    const [f, t] = snap.schedule.split('-');
    lab = 'Waiting for ' + f + ' (runs ' + f + ' to ' + t + ')';
  }
  if (snap.held && snap.waiting > 0) lab = 'Waiting while a full-screen game or film runs';
  $('#bigLab').textContent = lab;
  $('#stRunning').textContent = snap.running;
  $('#stWaiting').textContent = snap.waiting;
  $('#stToday').textContent = fmtSize(snap.today || 0);
  drawGraph();
}

function niceMax(v) {
  const mb = 1048576;
  if (v <= mb) return mb;
  const steps = [2, 5, 10, 20, 30, 50, 100, 200, 500, 1000];
  for (const s of steps) if (v <= s * mb) return s * mb;
  return Math.ceil(v / (1000 * mb)) * 1000 * mb;
}

function drawGraph() {
  const h = snap.history || [];
  const svg = $('#graph');
  const W = 600, H = 120;
  const cs = getComputedStyle(document.documentElement);
  const acc = cs.getPropertyValue('--accent').trim() || '#a8c7ff', gl = cs.getPropertyValue('--line').trim() || '#232428';
  const max = niceMax(Math.max(0, ...h) * 1.1);
  $('#graphMax').textContent = fmtSpeed(max).replace(/\.0 /, ' ');
  let grid = '';
  for (let k = 0; k < 3; k++) {
    const y = 2 + k * 58;
    grid += `<line x1="0" x2="${W}" y1="${y}" y2="${y}" stroke="${gl}" stroke-width="1" vector-effect="non-scaling-stroke"/>`;
  }
  if (h.length < 2) { svg.innerHTML = grid; return; }
  const step = W / (h.length - 1);
  let d = '';
  h.forEach((v, i) => {
    const x = (i * step).toFixed(1);
    const y = (H - 2 - (v / max) * (H - 6)).toFixed(1);
    d += (i ? 'L' : 'M') + x + ',' + y;
  });
  svg.innerHTML = grid +
    `<defs><linearGradient id="gf" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="${acc}" stop-opacity=".22"/><stop offset="1" stop-color="${acc}" stop-opacity="0"/></linearGradient></defs>` +
    `<path d="${d}L${W},${H}L0,${H}Z" fill="url(#gf)"/>` +
    `<path d="${d}" fill="none" stroke="${acc}" stroke-width="1.6" vector-effect="non-scaling-stroke"/>`;
}

// ---------- queue (rows are kept and updated, never rebuilt, so clicks are never lost) ----------
const rows = new Map();

// Groups: downloads with the same "set" (a game's parts, a playlist, a batch
// list, a grabbed page's files) show as one row; open it to see each one.
let openGroups = new Set();
try { openGroups = new Set(JSON.parse(localStorage.getItem('openGroups') || '[]')); } catch { /* not kept */ }
// (The window tests unfold every group, so they can see each file: groupsOpenAll.)
function openAll() { try { return localStorage.getItem('groupsOpenAll') === '1'; } catch { return false; } }
function isOpen(name) { return openAll() ? !openGroups.has(name) : openGroups.has(name); }
function toggleGroup(name) { if (openGroups.has(name)) openGroups.delete(name); else openGroups.add(name); saveOpenGroups(); }
function saveOpenGroups() { try { localStorage.setItem('openGroups', JSON.stringify([...openGroups])); } catch { /* not kept */ } }
let kind = 'all';
const KIND_LIST = [['all', 'Everything'], ['Videos', 'Videos'], ['Music', 'Music'], ['Pictures', 'Pictures'], ['Documents', 'Documents'],
  ['Programs', 'Programs'], ['Compressed', 'Compressed'], ['Other', 'Other'], ['torrents', 'Torrents'], ['groups', 'Groups']];

// A small picture for each kind of file (drawn, so it stays sharp at any size).
const ICONS = {
  Videos: '<rect x="1.5" y="3" width="13" height="10" rx="2"/><path d="M6.5 5.8v4.4L10.3 8z" fill="currentColor" stroke="none"/>',
  Music: '<path d="M6 12V3.6l6.5-1.6v8.4"/><circle cx="4.3" cy="12" r="1.7"/><circle cx="10.8" cy="10.4" r="1.7"/>',
  Pictures: '<rect x="1.5" y="2.5" width="13" height="11" rx="2"/><circle cx="5.5" cy="6" r="1.3"/><path d="M2 12l3.8-3.6 2.7 2.5 2-1.8L14 12.4"/>',
  Documents: '<path d="M4 1.5h5.2L12.5 4.8v9.7H4z"/><path d="M9 1.8v3.3h3.3M6 8h4.5M6 10.5h4.5"/>',
  Programs: '<rect x="1.5" y="2.5" width="13" height="11" rx="2"/><path d="M1.5 5.5h13M5 8.5l1.8 1.5L5 11.5M8.5 11.5H11"/>',
  Compressed: '<rect x="2.5" y="1.5" width="11" height="13" rx="2"/><path d="M8 1.5v2M8 4.5v1M8 6.5v1"/><rect x="6.6" y="8.3" width="2.8" height="3" rx=".6"/>',
  Other: '<path d="M4 1.5h5.2L12.5 4.8v9.7H4z"/><path d="M9 1.8v3.3h3.3"/>',
  torrent: '<circle cx="4" cy="8" r="2"/><circle cx="12" cy="3.8" r="2"/><circle cx="12" cy="12.2" r="2"/><path d="M5.8 7l4.4-2.2M5.8 9l4.4 2.2"/>',
  group: '<rect x="1.5" y="5.5" width="10" height="8.5" rx="1.5"/><path d="M4 3.5h8.5a1.5 1.5 0 0 1 1.5 1.5v6.5"/>',
};
function setIcon(r, kindName) {
  const k = ICONS[kindName] ? kindName : 'Other';
  const ic = r.querySelector('.ic');
  if (ic.dataset.k === k) return;
  ic.dataset.k = k;
  ic.className = 'ic k-' + k;
  ic.innerHTML = '<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.3" stroke-linecap="round" stroke-linejoin="round">' + ICONS[k] + '</svg>';
}

// A picture of a finished video or picture (asked for once, then kept).
const thumbs = new Map();
function showThumb(v) {
  const img = $('#dThumb');
  const can = !!v && v.status === 'done' && !v.torrent && (v.category === 'Videos' || v.category === 'Pictures');
  if (can && !thumbs.has(v.id)) {
    thumbs.set(v.id, '');
    api().Thumb(v.id).then((u) => { thumbs.set(v.id, u || ''); if (u && selected === v.id) renderDetail(); }, () => {});
  }
  const url = can ? thumbs.get(v.id) : '';
  img.hidden = !url;
  if (url && img.getAttribute('src') !== url) img.src = url;
  img.alt = url ? 'Picture of ' + v.fileName : '';
  $('#dMap').hidden = !!url; // a finished video shows its picture instead of its parts
  $('#dLegend').hidden = !!url;
}

function groupsOf(list) {
  const by = new Map();
  for (const v of list) if (v.set) { if (!by.has(v.set)) by.set(v.set, []); by.get(v.set).push(v); }
  for (const [k, l] of by) if (l.length < 2) by.delete(k); // one alone is just a download
  return by;
}
function inKind(v, groups) {
  if (kind === 'all') return true;
  if (kind === 'torrents') return !!v.torrent;
  if (kind === 'groups') return groups.has(v.set);
  return v.category === kind && !v.torrent;
}
function groupSum(l) {
  const s = { n: l.length, done: 0, running: 0, paused: 0, problem: 0, size: 0, got: 0, speed: 0, known: true, eta: 0 };
  for (const v of l) {
    if (v.status === 'done') s.done++;
    if (v.status === 'running') s.running++;
    if (v.status === 'paused') s.paused++;
    if (v.status === 'error' || v.scan === 'threat') s.problem++;
    if (v.size > 0) { s.size += v.size; s.got += Math.min(v.downloaded, v.size); } else if (v.status !== 'done') s.known = false;
    s.speed += v.speed || 0;
  }
  s.pct = s.known && s.size > 0 ? (s.got / s.size) * 100 : (s.done / s.n) * 100;
  s.eta = s.speed > 0 && s.known ? Math.round((s.size - s.got) / s.speed) : -1;
  return s;
}
function groupStatus(s) {
  if (s.done === s.n) return ['All ' + s.n + ' done', 'done'];
  if (s.problem) return [s.problem + ' with a problem', 'problem'];
  if (s.running) return [s.speed > 0 ? fmtSpeed(s.speed) : 'Connecting', ''];
  if (s.paused === s.n - s.done) return ['Paused', ''];
  return ['Waiting', ''];
}

function qrow(key, onClick) {
  let r = rows.get(key);
  if (!r) {
    r = el('button', 'qi');
    r.type = 'button';
    r.draggable = true;
    const t = el('span', 't');
    const ic = el('span', 'ic'); ic.setAttribute('aria-hidden', 'true');
    t.append(ic, el('span', 'qn'), el('span', 'qs'));
    const bar = el('span', 'bar');
    bar.append(el('b'));
    r.append(t, bar);
    r.addEventListener('click', (e) => {
      if (e.ctrlKey || e.metaKey) { e.preventDefault(); togglePick(key); return; }
      if (e.shiftKey) { e.preventDefault(); pickRange(key); return; }
      if (picked.size) clearPicks(false);
      pickAnchor = key;
      onClick(e);
    });
    rows.set(key, r);
  }
  return r;
}

let dragKey = ''; // the row being dragged
function renderQueue() {
  if (dragKey) return; // moving rows while one is dragged would cancel the drag
  const list = $('#qlist');
  const counts = { all: 0, active: 0, done: 0, problem: 0 };
  const groups = groupsOf(snap.downloads);
  const kc = {}; for (const [k] of KIND_LIST) kc[k] = 0;
  const seen = new Set();
  const drawn = new Set();
  let prev = null;
  const place = (r) => {
    const want = prev ? prev.nextSibling : list.firstChild;
    if (want !== r) list.insertBefore(r, want);
    prev = r;
  };
  for (const v of snap.downloads) {
    kc.all++;
    if (v.torrent) kc.torrents++; else if (kc[v.category] != null) kc[v.category]++;
    if (groups.has(v.set)) kc.groups++;
    if (!inKind(v, groups)) continue;
    counts.all++;
    if (['asking', 'link', 'running', 'waiting', 'checking', 'paused'].includes(v.status)) counts.active++;
    if (v.status === 'done') counts.done++;
    if (v.status === 'error' || v.scan === 'threat') counts.problem++;
  }
  for (const v of snap.downloads) {
    const grp = groups.get(v.set);
    if (grp && !drawn.has(v.set)) {
      // The group's row stands where its newest download is.
      drawn.add(v.set);
      const name = v.set;
      const key = 'g:' + name;
      seen.add(key);
      const r = qrow(key, () => {
        if (selected === key) { toggleGroup(name); actionsKey = ''; renderQueue(); renderDetail(); } else select(key);
      });
      if (r.dataset.set !== name) { r.classList.add('grp'); r.dataset.set = name; }
      setIcon(r, 'group');
      const sum = groupSum(grp);
      const open = isOpen(name);
      const qn = r.querySelector('.qn');
      const qkey = open + '|' + name + '|' + grp.length;
      if (qn.dataset.k !== qkey) {
        qn.dataset.k = qkey;
        qn.textContent = '';
        qn.append(el('span', 'caret' + (open ? ' open' : ''), '▸'), el('span', 'gname', name), el('span', 'gcount', grp.length + ' files'));
      }
      const [word, cls] = groupStatus(sum);
      const barCls = 'bar ' + (sum.done === sum.n ? 'done' : sum.running ? '' : sum.problem ? 'problem' : 'paused');
      const hide = !grp.some((x) => inFilter(x) && inKind(x, groups));
      const look = [qkey, word, cls, barCls, sum.pct, key === selected || picked.has(key), picked.has(key), hide].join('\u0001');
      if (r._look !== look) {
        r._look = look;
        r.title = name + ' (' + grp.length + ' files). Click again to show or hide them.';
        r.setAttribute('aria-expanded', open);
        const qs = r.querySelector('.qs');
        qs.textContent = word; qs.className = 'qs ' + cls;
        const bar = r.querySelector('.bar');
        bar.className = barCls;
        bar.firstChild.style.width = sum.pct + '%';
        r.classList.toggle('sel', key === selected || picked.has(key));
        r.classList.toggle('picked', picked.has(key));
        r.hidden = hide;
      }
      place(r);
      for (const c of grp) drawOne(c, true, !open);
      continue;
    }
    if (grp) continue; // drawn with its group
    drawOne(v, false, false);
  }
  function drawOne(v, child, folded) {
    seen.add(v.id);
    const r = qrow(v.id, () => select(v.id));
    const [word, cls] = queueStatus(v);
    const barCls = 'bar ' + (v.status === 'paused' || v.status === 'waiting' || v.status === 'asking' || v.status === 'link' ? 'paused' : v.status === 'done' ? 'done' : v.status === 'error' ? 'problem' : '');
    const hide = folded || !inFilter(v) || !inKind(v, groups);
    const look = [child, v.fileName, v.torrent ? 'torrent' : v.category, word, cls, barCls, pct(v), v.id === selected || picked.has(v.id), picked.has(v.id), hide].join('\u0001');
    if (r._look !== look) { // only rows that look different are touched (3,000 rows, twice a second)
      r._look = look;
      r.dataset.id = v.id;
      r.classList.toggle('child', child);
      r.querySelector('.qn').textContent = v.fileName;
      setIcon(r, v.torrent ? 'torrent' : v.category);
      r.title = v.fileName;
      const qs = r.querySelector('.qs');
      qs.textContent = word;
      qs.className = 'qs ' + cls;
      const bar = r.querySelector('.bar');
      bar.className = barCls;
      bar.firstChild.style.width = pct(v) + '%';
      r.classList.toggle('sel', v.id === selected || picked.has(v.id));
      r.classList.toggle('picked', picked.has(v.id));
      r.hidden = hide;
    }
    place(r);
  }
  for (const [id, r] of rows) if (!seen.has(id)) { r.remove(); rows.delete(id); }
  $('#cAll').textContent = counts.all;
  $('#cActive').textContent = counts.active;
  $('#cDone').textContent = counts.done;
  $('#cProblem').textContent = counts.problem;
  $('#qempty').hidden = snap.downloads.length > 0;
  renderKinds(kc);
}

const SIDE_ICONS = {
  all: '<path d="M3 4h10M3 8h10M3 12h10"/>', torrents: ICONS.torrent, groups: ICONS.group,
  grabbed: '<path d="M8 2v7M5 6.5l3 3 3-3"/><path d="M3 11.5v2h10v-2"/>',
  history: '<circle cx="8" cy="8" r="6"/><path d="M8 4.8V8l2.2 1.6"/>',
  feeds: '<path d="M3 3.5a9.5 9.5 0 0 1 9.5 9.5M3 7.5A5.5 5.5 0 0 1 8.5 13"/><circle cx="3.8" cy="12.2" r="1"/>',
  phone: '<rect x="4.5" y="1.5" width="7" height="13" rx="1.5"/><path d="M7 12.3h2"/>',
};
function kindIcon(k) {
  const s = el('span', 'kic');
  s.innerHTML = '<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">' + (SIDE_ICONS[k] || ICONS[k] || ICONS.Other) + '</svg>';
  return s;
}

function renderKinds(kc) {
  const box = $('#kinds');
  if (!box.childElementCount) {
    for (const [k, label] of KIND_LIST) {
      const b = el('button', 'kind'); b.type = 'button'; b.dataset.k = k;
      b.append(kindIcon(k), el('span', 'kl', label), el('b'));
      b.addEventListener('click', () => { kind = k; selected = null; renderQueue(); renderDetail(); });
      box.append(b);
    }
    const gb = el('button', 'kind grabbed'); gb.type = 'button'; gb.id = 'kGrabbed';
    gb.append(kindIcon('grabbed'), el('span', 'kl', 'Saved pages'));
    gb.addEventListener('click', () => openGrabbed('search'));
    const hb = el('button', 'kind'); hb.type = 'button'; hb.id = 'kHistory';
    hb.append(kindIcon('history'), el('span', 'kl', 'History'));
    hb.addEventListener('click', () => openHistory());
    const fb = el('button', 'kind'); fb.type = 'button'; fb.id = 'kFeeds';
    fb.append(kindIcon('feeds'), el('span', 'kl', 'New episodes'));
    fb.addEventListener('click', () => openFeeds());
    const pb = el('button', 'kind'); pb.type = 'button'; pb.id = 'kPhone';
    pb.append(kindIcon('phone'), el('span', 'kl', 'Phone remote'));
    pb.addEventListener('click', () => openRemote());
    box.append(gb, hb, fb, pb);
  }
  for (const b of box.querySelectorAll('.kind[data-k]')) {
    const k = b.dataset.k;
    b.classList.toggle('on', kind === k);
    b.classList.toggle('zero', !kc[k] && k !== 'all');
    b.setAttribute('aria-pressed', kind === k);
    b.querySelector('b').textContent = kc[k] || '';
  }
}

function select(id) {
  selected = id;
  // A download inside a folded group: unfold it, so the chosen one shows.
  const v = snap.downloads.find((x) => x.id === id);
  if (v && v.set && !isOpen(v.set) && groupsOf(snap.downloads).has(v.set)) { toggleGroup(v.set); renderQueue(); }
  for (const [rid, r] of rows) { r.classList.toggle('sel', rid === id); r._look = ''; }
  renderDetail();
}

// ---------- many at once ----------
function pickedIds() {
  const ids = new Set();
  for (const k of picked) {
    if (k.startsWith('g:')) { for (const v of snap.downloads) if (v.set === k.slice(2)) ids.add(v.id); } else ids.add(k);
  }
  return [...ids];
}
function visibleKeys() { return [...$('#qlist').children].filter((r) => !r.hidden && r.classList.contains('qi')).map(rowKey); }
function showPicks() {
  for (const [k, r] of rows) { r.classList.toggle('picked', picked.has(k)); r.classList.toggle('sel', k === selected || picked.has(k)); r._look = ''; }
  actionsKey = '';
  renderDetail();
}
function togglePick(key) {
  if (!picked.size && selected && selected !== key) picked.add(selected);
  if (picked.has(key)) picked.delete(key); else picked.add(key);
  pickAnchor = key;
  if (picked.size === 1) { const only = [...picked][0]; picked.clear(); select(only); return; }
  showPicks();
}
function pickRange(key) {
  const keys = visibleKeys();
  const from = keys.indexOf(pickAnchor || selected);
  const to = keys.indexOf(key);
  if (from < 0 || to < 0) { togglePick(key); return; }
  picked.clear();
  for (let i = Math.min(from, to); i <= Math.max(from, to); i++) picked.add(keys[i]);
  if (picked.size === 1) { picked.clear(); select(key); return; }
  showPicks();
}
function pickAll() {
  const keys = visibleKeys();
  picked.clear();
  for (const k of keys) {
    // An open group's own row and its files would count the files twice: take the files.
    if (k.startsWith('g:') && isOpen(k.slice(2))) continue;
    picked.add(k);
  }
  if (picked.size === 1) { const only = [...picked][0]; picked.clear(); select(only); return; }
  showPicks();
}
function clearPicks(redraw = true) {
  picked.clear();
  if (redraw) showPicks();
}
function renderMulti() {
  const ids = pickedIds();
  const list = snap.downloads.filter((v) => ids.includes(v.id));
  let size = 0, unknown = 0;
  for (const v of list) { if (v.size > 0) size += v.size; else unknown++; }
  const count = (f) => list.filter(f).length;
  const running = count((v) => ['running', 'waiting', 'link', 'checking'].includes(v.status));
  const stopped = count((v) => v.status === 'paused' || v.status === 'error');
  const done = count((v) => v.status === 'done');
  const problems = count((v) => v.status === 'error');
  $('#mName').textContent = list.length + ' downloads selected';
  $('#mMeta').textContent = [size ? fmtSize(size) + (unknown ? ' + ' + unknown + ' of unknown size' : '') : '', running ? running + ' downloading or waiting' : '', stopped ? stopped + ' stopped' : '', done ? done + ' finished' : '', problems ? problems + ' with a problem' : ''].filter(Boolean).join(' · ');
  const key = 'm|' + ids.join(',') + '|' + running + '|' + stopped;
  if (actionsKey === key) return;
  actionsKey = key;
  const b = [];
  if (running) b.push(button('Pause', 'primary', async () => { for (const id of ids) await api().Pause(id); refreshSoon(); }));
  if (stopped) b.push(button('Resume', running ? '' : 'primary', async () => { for (const id of ids) await api().Resume(id); refreshSoon(); }));
  b.push(button('Move to a group…', '', () => openMoveToGroup(ids)));
  b.push(button('Copy links', '', () => call(api().CopyText(list.map((v) => v.url).join('\n'))).then(() => toast(list.length + ' links copied.'))));
  b.push(button('Remove…', 'danger', () => removeMany(list)));
  b.push(button('Clear selection', '', () => clearPicks()));
  $('#mActions').replaceChildren(...b);
}
function removeMany(list) {
  const done = list.filter((v) => v.status === 'done').length;
  const go = async (del) => {
    for (const v of list) { await api().Remove(v.id, del); const r = rows.get(v.id); if (r) r.remove(); rows.delete(v.id); }
    picked.clear(); selected = null; actionsKey = '';
    toast(list.length + ' downloads removed' + (del ? ' and their files deleted.' : ' from the list.'));
    refreshSoon();
  };
  ask('Remove ' + list.length + ' downloads?', done
    ? 'Remove them from the list only, or also delete their ' + done + ' finished files from the computer? Deleted files do not go to the Recycle Bin.'
    : 'None of them is finished. Unfinished pieces on the disk are deleted either way.',
  [['Cancel', ''], ['Remove and delete the files', 'danger', () => go(true)], ['Remove from list', 'primary', () => go(false)]]);
}

// ---------- details ----------
let actionsKey = '';
let cells = null;

function current() { return snap.downloads.find((v) => v.id === selected); }
function currentGroup() {
  if (!selected || !selected.startsWith('g:')) return null;
  const name = selected.slice(2);
  const l = snap.downloads.filter((v) => v.set === name);
  return l.length >= 2 ? { name, list: l } : null;
}

function renderDetail() {
  // Forget picks that are gone or hidden by the filter.
  for (const k of [...picked]) { const r = rows.get(k); if (!r || r.hidden) picked.delete(k); }
  const multi = picked.size >= 2;
  $('#dMulti').hidden = !multi;
  if (multi) { $('#dempty').hidden = true; $('#dbody').hidden = true; renderMulti(); return; }
  const grp = currentGroup();
  if (grp) { renderGroupDetail(grp); return; }
  let v = current();
  if (!v && snap.downloads.length) {
    const groups = groupsOf(snap.downloads);
    const first = snap.downloads.find((x) => inFilter(x) && inKind(x, groups)) || snap.downloads[0];
    if (groups.has(first.set)) { select('g:' + first.set); return; }
    selected = first.id;
    for (const [rid, r] of rows) { r.classList.toggle('sel', rid === selected); r._look = ''; }
    v = first;
  }
  $('#dempty').hidden = !!v;
  $('#dbody').hidden = !v;
  $('#dempty').textContent = snap.downloads.length ? 'Select a download to see its parts.' : 'Nothing here yet.';
  if (!v) { actionsKey = ''; return; }

  $('#dName').textContent = v.fileName;
  $('#dMeta').textContent = metaLine(v);
  renderBanners(v);
  showThumb(v);

  if (!cells) {
    const map = $('#dMap');
    cells = [];
    for (let i = 0; i < 160; i++) { const c = el('i'); map.append(c); cells.push(c); }
  }
  const m = decodeMap(v.map);
  for (let i = 0; i < 160; i++) {
    const c = 'c' + (m[i] || 0);
    if (cells[i].className !== c) cells[i].className = c;
  }

  const ws = v.workers || [];
  const table = $('#dWorkers');
  table.hidden = !(v.status === 'running' && ws.length);
  if (!table.hidden) {
    const body = table.tBodies[0];
    body.textContent = '';
    for (const w of ws) {
      const tr = el('tr');
      tr.append(el('td', '', String(w.n)), el('td', '', fmtSpeed(w.speed)), el('td', '', fmtSize(w.from)), el('td', '', String(w.retries)));
      body.append(tr);
    }
  }

  renderInfo(v);
  renderActions(v);
}

// The panel of a group: its total, a square per file, actions for all.
function renderGroupDetail(grp) {
  const sum = groupSum(grp.list);
  $('#dempty').hidden = true;
  $('#dbody').hidden = false;
  $('#dName').textContent = grp.name;
  const bits = [sum.done + ' of ' + sum.n + ' files done'];
  if (sum.known && sum.size > 0) bits.push(fmtSize(sum.got) + ' of ' + fmtSize(sum.size));
  if (sum.eta > 0 && sum.done < sum.n) bits.push(fmtEta(sum.eta));
  $('#dMeta').textContent = bits.join(', ');
  const bn = $('#dBanners'); bn.textContent = '';
  showThumb(null);
  if (sum.problem) bn.append(banner('warn', sum.problem === 1 ? 'One file has a problem. Open the group to see it.' : sum.problem + ' files have a problem. Open the group to see them.'));
  if (!cells) {
    const map = $('#dMap');
    cells = [];
    for (let i = 0; i < 160; i++) { const c = el('i'); map.append(c); cells.push(c); }
  }
  // Oldest file first (the list is newest first), one square per file (or a few files per square).
  const files = grp.list.slice().reverse();
  for (let i = 0; i < 160; i++) {
    const f = files[Math.floor((i * files.length) / 160)];
    const c = 'c' + (f.status === 'done' ? 2 : f.status === 'running' ? 1 : 0);
    if (cells[i].className !== c) cells[i].className = c;
  }
  $('#dWorkers').hidden = true;
  const dl = $('#dInfo');
  const items = [['Files', sum.n + (sum.running ? ', ' + sum.running + ' downloading now' : '')], ['Saved to', files[0].dir || ''], ['Added', fmtTime(files[0].added)]];
  const key = JSON.stringify(items);
  if (dl.dataset.key !== key) {
    dl.dataset.key = key; dl.textContent = '';
    for (const [k, val] of items) if (val) dl.append(el('dt', '', k), el('dd', '', val));
  }
  const busy = grp.list.some((v) => ['running', 'waiting', 'link'].includes(v.status));
  const stopped = grp.list.some((v) => v.status === 'paused' || v.status === 'error');
  const akey = 'g|' + grp.name + '|' + busy + '|' + stopped + '|' + isOpen(grp.name);
  if (akey === actionsKey) return;
  actionsKey = akey;
  const name = grp.name;
  const b = [];
  if (busy) b.push(button('Pause all', 'primary', () => call(api().PauseGroup(name))));
  if (stopped) b.push(button('Resume all', busy ? '' : 'primary', () => call(api().ResumeGroup(name))));
  const sh = button(isOpen(name) ? 'Hide the files' : 'Show the files', '', () => { toggleGroup(name); actionsKey = ''; renderQueue(); renderDetail(); });
  sh.id = 'gShow';
  b.push(sh);
  b.push(button('Open folder', '', () => call(api().OpenGroupFolder(name))));
  b.push(button('Rename', '', () => openRenameGroup(name)));
  b.push(button('Remove group', 'danger', () => {
    ask('Remove "' + name + '"?', 'This takes all ' + grp.list.length + ' downloads of the group off the list.', [
      ['Cancel', ''],
      ['Remove and delete the files', 'danger', async () => { await call(api().RemoveGroup(name, true)); selected = null; refreshSoon(); }],
      ['Remove from list', 'primary', async () => { await call(api().RemoveGroup(name, false)); selected = null; refreshSoon(); }],
    ]);
  }));
  $('#dActions').replaceChildren(...b);
}

function openRenameGroup(name) {
  const inp = el('input'); inp.type = 'text'; inp.id = 'grpName'; inp.value = name; inp.spellcheck = false;
  inp.setAttribute('aria-label', 'Group name');
  openDialog('Rename the group', [inp], [['Cancel', ''], ['Rename', 'primary', async () => {
    try { await api().RenameGroup(name, inp.value); } catch (e) { dialogError(String(e)); return true; }
    if (openGroups.delete(name)) { openGroups.add(inp.value.trim()); saveOpenGroups(); }
    selected = 'g:' + inp.value.trim(); refreshSoon();
  }]]);
}

// Go sends []byte as base64 text.
function decodeMap(m) {
  if (!m) return [];
  if (Array.isArray(m)) return m;
  try { const s = atob(m); const a = new Array(s.length); for (let i = 0; i < s.length; i++) a[i] = s.charCodeAt(i); return a; } catch { return []; }
}

function torrentPeople(tv) {
  if (!tv || !tv.peers) return '';
  return tv.peers === 1 ? '1 person' : tv.peers + ' people';
}
function metaLine(v) {
  if (v.torrent) return torrentLine(v);
  const from = v.host ? 'from ' + v.host : '';
  switch (v.status) {
    case 'running':
      if (v.video && v.stream) return [fmtSize(v.downloaded) + (v.size > 0 ? ' of ' + fmtSize(v.size) : ''), v.size > 0 ? fmtEta(v.eta) : '', 'getting the ' + v.stream, from].filter(Boolean).join(', ');
      if (v.size > 0) return [fmtSize(v.downloaded) + ' of ' + fmtSize(v.size), fmtEta(v.eta), from].filter(Boolean).join(', ');
      return [fmtSize(v.downloaded) + ' so far', from].filter(Boolean).join(', ');
    case 'asking': return [(v.size > 0 ? fmtSize(v.size) + ', w' : 'W') + 'aiting for you to choose where to save it', from].filter(Boolean).join(', ');
    case 'waiting': return [snap.held ? 'Waiting while a full-screen game or film runs' : snap.outside ? 'Waiting for the time you set' : 'Waiting for a free slot', from].filter(Boolean).join(', ');
    case 'link': return [(v.set ? 'Part of ' + v.set + '. ' : '') + 'Waiting for its download link', v.page ? 'from ' + hostName(v.page) : from].filter(Boolean).join(', ');
    case 'paused': return ['Paused at ' + fmtSize(v.downloaded) + (v.size > 0 ? ' of ' + fmtSize(v.size) : ''), from].filter(Boolean).join(', ');
    case 'checking': return 'Downloaded. Checking the file' + (v.size > 0 ? ' (' + fmtSize(v.size) + ')' : '') + '.';
    case 'done': return [fmtSize(v.size), 'finished ' + fmtTime(v.finished), from].filter(Boolean).join(', ');
    case 'error': return ['Stopped at ' + fmtSize(v.downloaded) + (v.size > 0 ? ' of ' + fmtSize(v.size) : ''), from].filter(Boolean).join(', ');
  }
  return '';
}

function torrentLine(v) {
  const tv = v.torrent;
  const files = tv.files === tv.all ? '' : tv.files + ' of ' + tv.all + ' files';
  switch (v.status) {
    case 'running':
      if (!tv.peers && v.downloaded === 0) return ['Looking for people who share it', files].filter(Boolean).join(', ');
      return [fmtSize(v.downloaded) + ' of ' + fmtSize(v.size), fmtEta(v.eta), 'from ' + (torrentPeople(tv) || 'nobody right now'), files].filter(Boolean).join(', ');
    case 'waiting': return [snap.held ? 'Waiting while a full-screen game or film runs' : snap.outside ? 'Waiting for the time you set' : 'Waiting for a free slot', files].filter(Boolean).join(', ');
    case 'paused': return ['Paused at ' + fmtSize(v.downloaded) + ' of ' + fmtSize(v.size), files].filter(Boolean).join(', ');
    case 'checking': return 'Downloaded. Checking the files.';
    case 'done':
      return [fmtSize(v.size), 'finished ' + fmtTime(v.finished), tv.seeding ? 'sharing back' + (tv.peers ? ' with ' + torrentPeople(tv) : '') : '', files].filter(Boolean).join(', ');
    case 'error': return ['Stopped at ' + fmtSize(v.downloaded) + ' of ' + fmtSize(v.size), files].filter(Boolean).join(', ');
  }
  return '';
}

function hostName(u) { try { return new URL(u).hostname.replace(/^www\./, ''); } catch { return ''; } }

function banner(kind, text) { return el('div', 'banner ' + kind, text); }

function renderBanners(v) {
  const box = $('#dBanners');
  const parts = [];
  if (v.status === 'error' && v.error) parts.push(banner('bad', v.error));
  if (v.status === 'done') {
    if (v.scan === 'threat') parts.push(banner('bad', v.scanDetail));
    // A clean or skipped scan is only a line in the details below (no box every time).
    if (v.risky && v.scan !== 'threat') parts.push(banner('warn', 'This is a program, or a file that can run code. Only open it if you trust ' + (v.torrent ? 'the place you got this torrent from' : (v.host || 'the site it came from')) + '.'));
  }
  if (v.note && v.status !== 'done') parts.push(banner('info', v.note));
  if (!v.resumable && !v.torrent && !v.live && v.status === 'running' && v.size !== 0) parts.push(banner('warn', 'This site does not allow resuming. If you pause it, it will start again from the beginning.'));
  const key = parts.map((p) => p.className + p.textContent).join('|');
  if (box.dataset.key !== key) { box.dataset.key = key; box.replaceChildren(...parts); }
}

function renderInfo(v) {
  const dl = $('#dInfo');
  const items = [];
  const add = (k, val, mono) => { if (val) items.push([k, val, mono]); };
  if (v.status === 'running' && !v.torrent) add('Connections', String((v.workers || []).length));
  add('Saved to', v.savedAs || (v.dir ? v.dir : ''));
  if (v.torrent) {
    const tv = v.torrent;
    if (v.status === 'running') add('People', tv.peers ? torrentPeople(tv) + (tv.seeders ? ', ' + tv.seeders + ' with all of it' : '') : 'none yet');
    add('Files', tv.files + ' of ' + tv.all + ' ticked');
    if (tv.uploaded || tv.seeding) add('Shared back', (tv.uploaded ? fmtSize(tv.uploaded) : 'nothing yet') + (tv.seeding ? (tv.up > 0 ? ', ' + fmtSpeed(tv.up) + ' now' : ', still sharing') : ''));
  }
  add(v.torrent ? 'Magnet link' : 'Link', v.url);
  if (v.status === 'done') add('SHA-256', v.sha256, true);
  if (v.scan && v.scan !== 'threat') add('Virus scan', v.scanDetail);
  if (v.unpacked && v.unpacked !== '-') add('Unpacked to', v.unpacked);
  add('Added', fmtTime(v.added));
  if (v.retries) add('Reconnects', String(v.retries));
  if (v.limit > 0 && v.status !== 'done') add('Speed limit', fmtSpeed(v.limit) + ' (its own)');
  const key = JSON.stringify(items);
  if (dl.dataset.key === key) return;
  dl.dataset.key = key;
  dl.textContent = '';
  for (const [k, val, mono] of items) dl.append(el('dt', '', k), el('dd', mono ? 'mono' : '', val));
}

function button(text, cls, fn) {
  const b = el('button', 'btn ' + (cls || ''), text);
  b.type = 'button';
  b.addEventListener('click', fn);
  return b;
}

function renderActions(v) {
  const key = v.id + '|' + v.unpacked + '|' + v.status + '|' + v.resumable + '|' + v.scan + '|' + v.risky + '|' + (v.torrent ? v.torrent.media : '-') + '|' + v.limit + '|' + (v.error || '').slice(0, 40);
  if (key === actionsKey) return;
  actionsKey = key;
  const box = $('#dActions');
  const id = v.id;
  const b = [];
  if (v.status === 'asking') b.push(button('Choose folder', 'primary', () => openSave(id)));
  if (v.status === 'running' && v.live) { const sr = button('Stop recording', 'primary', () => api().Pause(id)); sr.id = 'stopRec'; b.push(sr); }
  else if (v.status === 'running') b.push(button('Pause', 'primary', () => doPause(id)));
  if (v.status === 'waiting' || v.status === 'link') b.push(button('Pause', '', () => api().Pause(id)));
  if (v.status === 'paused' || v.status === 'error') b.push(button('Resume', 'primary', () => api().Resume(id)));
  if (canRefresh(v)) { const rf = button('Refresh link', '', () => openChangeLink(id)); rf.id = 'btnRefresh'; b.push(rf); }
  if (v.torrent && v.torrent.media > 0 && v.status !== 'checking') {
    const wn = button('Watch now', v.status === 'done' ? '' : 'primary', () => openWatch(id)); wn.id = 'watchNow'; b.unshift(wn);
  }
  if (v.torrent) { const cf = button('Choose files', '', () => openChooseFiles(id)); cf.id = 'chooseFiles'; b.push(cf); }
  if (['running', 'waiting', 'paused', 'link', 'error'].includes(v.status) && !v.live) {
    const lb = button(v.limit > 0 ? 'Limit: ' + fmtSpeed(v.limit) : 'Limit speed', '', () => openLimit(id)); lb.id = 'limitBtn'; b.push(lb);
  }
  if (v.status === 'error' && /opens a web page/.test(v.error || '') && !v.page) {
    const lk = button('Look for a video on it', '', () => openVideo(v.url));
    lk.id = 'lookVideo';
    b.push(lk);
  }
  if (v.status === 'done') {
    if (v.scan !== 'threat') b.push(button(v.torrent && v.torrent.all > 1 ? 'Open folder' : 'Open file', 'primary', () => doOpen(id)));
    b.push(button('Show in folder', '', () => call(api().OpenFolder(id))));
    if (v.scan !== 'threat' && !(v.torrent && v.torrent.all > 1)) { const ph = button('Send to phone', '', () => openPhone(id)); ph.id = 'sendPhone'; b.push(ph); }
    if (v.unpacked && v.unpacked !== '-') { const up = button('Open unpacked folder', '', () => call(api().OpenUnpacked(id))); up.id = 'openUnpacked'; b.splice(1, 0, up); }
  }
  b.push(button('Remove', 'danger', () => doRemove(id)));
  box.replaceChildren(...b);
}

// ---------- actions ----------
function call(p) { return Promise.resolve(p).catch((e) => toast(String(e))); }

function doPause(id) {
  const v = snap.downloads.find((x) => x.id === id);
  if (v && !v.resumable && v.size !== 0) {
    ask('Pause this download?', 'This site does not allow resuming. If you pause, it will start again from the beginning.',
      [['Keep downloading', ''], ['Pause anyway', 'primary', () => api().Pause(id)]]);
    return;
  }
  api().Pause(id);
}

function doOpen(id) {
  const v = snap.downloads.find((x) => x.id === id);
  if (v && v.risky) {
    ask('Open this file?', 'This is a program, or a file that can run code. Only open it if you trust ' + (v.torrent ? 'the place you got this torrent from' : (v.host || 'the site it came from')) + '.',
      [['Cancel', ''], ['Open', 'primary', () => call(api().OpenFile(id))]]);
    return;
  }
  call(api().OpenFile(id));
}

function doRemove(id) {
  const v = snap.downloads.find((x) => x.id === id);
  if (!v) return;
  const after = () => { if (selected === id) selected = null; };
  if (v.status === 'done') {
    ask('Remove "' + v.fileName + '"?', 'You can keep the file on your computer, or delete it too.',
      [['Cancel', ''], ['Delete the file too', 'danger', () => { after(); api().Remove(id, true); }], ['Remove from list', 'primary', () => { after(); api().Remove(id, false); }]]);
  } else {
    ask('Remove "' + v.fileName + '"?', 'The unfinished download and its part file will be deleted.',
      [['Cancel', ''], ['Remove', 'primary', () => { after(); api().Remove(id, true); }]]);
  }
}

// ---------- "Save file": choose the name and folder before it starts ----------
let saveFor = null; // id the Save box is open for
const decided = new Set(); // ids already answered (the next update may not show it yet)

// Open the Save box for the oldest download that is waiting for a folder.
function maybeAsk() {
  if (dlgOpen) return;
  const asking = snap.downloads.filter((v) => v.status === 'asking' && !decided.has(v.id));
  if (asking.length) openSave(asking[asking.length - 1].id);
}
function refreshSoon() { api().Snapshot().then((s) => { setSnap(s); render(); maybeAsk(); }); }

async function openSave(id) {
  let plan;
  try { plan = await api().Plan(id, '', ''); } catch (e) { toast(String(e)); return; }
  if (dlgOpen) return;
  saveFor = id;
  selected = id;
  render();
  let nameTouched = false, dirTouched = false;

  const name = el('input'); name.type = 'text'; name.id = 'svName'; name.value = plan.name; name.spellcheck = false;
  const lName = el('label', '', 'File name'); lName.htmlFor = 'svName';
  const meta = el('div', 'hint'); meta.id = 'svMeta';
  const dir = el('input'); dir.type = 'text'; dir.id = 'svDir'; dir.value = plan.dir; dir.spellcheck = false;
  const lDir = el('label', '', 'Save in'); lDir.htmlFor = 'svDir';
  const browse = button('Browse', '', async () => {
    const picked = await api().ChooseFolder(dir.value);
    if (picked) { dir.value = picked; dirTouched = true; remember.checked = true; update(); }
  });
  browse.id = 'svBrowse';
  const rowDir = el('div', 'row'); rowDir.append(dir, browse);
  const note = el('div', 'banner warn'); note.id = 'svNote'; note.hidden = true;
  const remember = el('input'); remember.type = 'checkbox'; remember.id = 'svRemember';
  const remText = el('span');
  const remLab = el('label', 'check'); remLab.append(remember, remText);
  const noAsk = el('input'); noAsk.type = 'checkbox'; noAsk.id = 'svNoAsk';
  const noAskLab = el('label', 'check small'); noAskLab.append(noAsk, document.createTextNode("Don't ask again: save new downloads straight to these folders"));

  function show(p) {
    plan = p;
    if (!nameTouched && name.value !== p.name) name.value = p.name;
    if (!dirTouched && dir.value !== p.dir) dir.value = p.dir;
    const size = p.size >= 0 ? fmtSize(p.size) : (p.checking ? 'Finding the size…' : 'Size not known');
    meta.textContent = [size, p.category, p.host ? 'from ' + p.host : ''].filter(Boolean).join(' · ');
    remText.textContent = 'Always save ' + p.category + ' files in this folder';
    note.hidden = !p.exists;
    note.textContent = p.exists ? 'A file called "' + p.name + '" is already there. This one will be saved as "' + p.saveAs + '".' : '';
  }
  let seq = 0;
  async function update() {
    const my = ++seq;
    try {
      const p = await api().Plan(id, name.value, dirTouched ? dir.value : '');
      if (my === seq && saveFor === id) show(p);
    } catch (e) { /* removed meanwhile */ }
  }
  // While SwiftGet is still asking the site for the size and name, look again.
  (function poll() {
    if (saveFor !== id || !plan.checking) return;
    setTimeout(async () => { if (saveFor === id) { await update(); poll(); } }, 300);
  })();

  async function decide(start) {
    try {
      await api().Confirm(id, name.value, dir.value, remember.checked, start);
      if (noAsk.checked) {
        const s = await api().GetSettings();
        await api().SaveSettings({ ...s, askWhere: false });
        toast('SwiftGet will not ask again. You can switch asking back on in Settings.');
      }
      decided.add(id);
      saveFor = null;
      return false;
    } catch (e) { dialogError(String(e)); return true; }
  }
  const later = () => decide(false);
  const btns = openDialog('Save file', [lName, name, meta, lDir, rowDir, note, remLab, noAskLab], [
    ['Cancel download', 'danger', async () => { decided.add(id); saveFor = null; if (selected === id) selected = null; await api().Remove(id, true); }],
    ['Later', '', later],
    ['Download', 'primary', () => decide(true)],
  ]);
  btns[0].id = 'svCancel'; btns[1].id = 'svLater'; btns[2].id = 'svStart';
  // Escape keeps the download (paused), it never throws it away.
  dlgEscape = async () => { if (!(await later())) closeDialog(); };
  show(plan);
  name.addEventListener('input', () => { nameTouched = true; update(); });
  dir.addEventListener('input', () => { dirTouched = true; remember.checked = true; update(); });
  for (const i of [name, dir]) i.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); btns[2].click(); } });
  // Select the name without its ending, so typing a new name keeps ".pdf".
  setTimeout(() => { const dot = name.value.lastIndexOf('.'); name.setSelectionRange(0, dot > 0 ? dot : name.value.length); }, 0);
}

// ---------- dialogs ----------
let dlgOpen = false;
let dlgGen = 0; // counts opened boxes: a slow box does not open over (or after) a newer one
let lastFocus = null;
let dlgEscape = null; // what Escape does in the open dialog (default: close it)

function openDialog(title, bodyNodes, buttons) {
  dlgGen++;
  lastFocus = document.activeElement;
  $('#dlg').classList.remove('wide', 'search', 'settings', 'welcome', 'supportbox');
  dlgEscape = null;
  $('#dlgTitle').textContent = title;
  $('#dlgBody').replaceChildren(...bodyNodes);
  $('#dlgErr').hidden = true;
  const btns = buttons.map(([text, cls, fn]) => button(text, cls, async () => {
    if (!fn) { closeDialog(); return; }
    const keep = await fn();
    if (keep !== true) closeDialog();
  }));
  $('#dlgBtns').replaceChildren(...btns);
  $('#veil').hidden = false;
  dlgOpen = true;
  const first = $('#dlg').querySelector('textarea, input') || btns[btns.length - 1];
  setTimeout(() => first && first.focus(), 0);
  return btns;
}
function closeDialog() {
  const pl = document.getElementById('player');
  if (pl) { pl.pause(); pl.removeAttribute('src'); pl.load(); pl.remove(); }
  $('#veil').hidden = true;
  dlgOpen = false;
  dlgEscape = null;
  setTimeout(maybeAsk, 0); // another download may be waiting for its folder
  if (lastFocus && lastFocus.focus) lastFocus.focus();
}
function dialogError(msg) { const e = $('#dlgErr'); e.textContent = msg; e.hidden = false; }
function ask(title, text, buttons) { openDialog(title, [el('p', '', text)], buttons); }

// The cup in the top bar: shown only when a card page or a wallet is set up (bridge/support.go).
let support = null;
async function loadSupport() {
  try { support = await api().Support(); } catch { support = null; }
  $('#btnSupport').hidden = !(support && (support.card || support.qr));
}
const COIN_USDT = '<svg viewBox="0 0 32 32" aria-hidden="true"><circle cx="16" cy="16" r="16" fill="#26a17b"/><path fill="#fff" d="M9 8h14v3.6h-5v2.3c3.7.25 6.4 1 6.400 1.900s-2.700 1.650-6.400 1.900V25h-4v-7.300c-3.700-.25-6.400-1-6.400-1.900s2.700-1.650 6.400-1.900v-2.300H9zM16 15c-3.300 0-6 .4-6 .85s2.700.85 6 .85 6-.4 6-.85S19.300 15 16 15z"/></svg>';
const ICON_COPY = '<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><rect x="5.5" y="5.5" width="8" height="8" rx="1.8"/><path d="M10.5 5.500V4A1.500 1.500 0 0 0 9 2.500H4A1.500 1.500 0 0 0 2.500 4v5A1.500 1.500 0 0 0 4 10.500h1.500"/></svg>';
// Design "Side by side" (20 Dec): the code on the left, the details and one button on the right.
function openSupport() {
  const w = support.wallet;
  const coin = () => { const s = el('span', 'supcoin'); s.innerHTML = w.coin === 'USDT' ? COIN_USDT : ''; return s; };
  const parts = [];
  if (support.qr) {
    const left = el('div', 'supleft');
    const tile = el('div', 'supqr'); tile.id = 'supQR';
    const n = support.qrSize;
    const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
    svg.setAttribute('viewBox', '0 0 ' + n + ' ' + n);
    svg.setAttribute('shape-rendering', 'crispEdges');
    svg.setAttribute('role', 'img');
    svg.setAttribute('aria-label', 'QR code of the wallet address');
    const p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    p.setAttribute('d', support.qr); p.setAttribute('fill', '#111214');
    svg.append(p); tile.append(svg);
    if (w.coin === 'USDT') { const mid = el('span', 'supmid'); mid.append(coin()); tile.append(mid); }
    left.append(tile, el('span', '', 'Scan with your wallet app'));
    parts.push(left);
  }
  const right = el('div', 'supright');
  const x = el('button', 'btn icon small supx'); x.type = 'button'; x.title = 'Close'; x.setAttribute('aria-label', 'Close');
  x.innerHTML = '<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" aria-hidden="true"><path d="M4 4l8 8M12 4l-8 8"/></svg>';
  x.addEventListener('click', closeDialog);
  right.append(x, el('p', 'supsub', 'SwiftGet is free and has no ads. Any amount helps keep it going.'));
  let first = null;
  if (support.qr) {
    const dl = el('dl', 'supinfo');
    const row = (k, ...v) => { const d = el('dd'); d.append(...v); dl.append(el('dt', '', k), d); };
    row('Coin', coin(), w.coin);
    row('Network', w.network);
    if (w.min) row('Minimum', w.min + ' ' + w.coin);
    const a = w.address;
    const addr = el('div', 'supaddr'); addr.id = 'supAddr';
    addr.append(el('b', '', a.slice(0, 5)), a.slice(5, -5), el('b', '', a.slice(-5)));
    const copy = button('', 'primary', () => call(api().CopyText(a)).then(() => {
      label.textContent = 'Copied';
      setTimeout(() => { label.textContent = 'Copy address'; }, 2000);
    }));
    copy.id = 'supCopy'; copy.innerHTML = ICON_COPY;
    const label = el('span', '', 'Copy address');
    copy.append(label);
    right.append(dl, addr, copy);
    first = copy;
  }
  if (support.card) {
    const c = button(support.qr ? 'Pay by card instead' : 'Pay by card', support.qr ? '' : 'primary', () => call(api().OpenWebPage(support.card)));
    c.id = 'supCard';
    right.append(c);
    first = first || c;
  }
  if (support.qr) right.append(el('p', 'supnote', 'Other coins or networks can be lost.'));
  const box = el('div', 'support' + (support.qr ? '' : ' one'));
  box.append(...parts, right);
  openDialog('Support SwiftGet', [box], []);
  $('#dlg').classList.add('supportbox');
  setTimeout(() => first && first.focus({ focusVisible: false }), 0);
}

async function openAdd(prefill) {
  const ta = el('textarea');
  ta.placeholder = 'https://example.com/file.zip';
  ta.setAttribute('aria-label', 'Download links');
  ta.spellcheck = false;
  const lab = el('label', '', 'Paste a link. For several downloads, put one link on each line.');
  const hint = el('div', 'hint', 'Press Enter to start. Shift+Enter makes a new line. Magnet links work too.');
  const tfile = button('Open a .torrent file…', 'small', async () => {
    try { const s = await api().PickTorrentFile(); if (s) { closeDialog(); openTorrent(s); } } catch (e) { dialogError(String(e)); }
  });
  tfile.id = 'btnTorrentFile';
  // Check every link first: is it there, how big (before anything downloads).
  const checkOut = el('div', 'checklist'); checkOut.id = 'checkList'; checkOut.hidden = true;
  const check = button('Check links', 'small', async () => {
    if (!ta.value.trim()) { dialogError('Paste a link first.'); return; }
    check.disabled = true; check.textContent = 'Checking…';
    let res = [];
    try { res = (await api().CheckLinks(ta.value)) || []; } catch (e) { dialogError(String(e)); }
    check.disabled = false; check.textContent = 'Check links';
    checkOut.textContent = '';
    let good = 0, size = 0, unknown = 0;
    for (const c of res) {
      const r = el('div', 'ck ' + (c.ok ? 'ok' : 'bad'));
      r.append(el('span', 'ckm', c.ok ? '✓' : '✗'), el('span', 'ckn', c.ok ? (c.name || c.url) : c.url),
        el('span', 'cks', c.ok ? (c.size >= 0 ? fmtSize(c.size) : 'size not known') : c.why));
      checkOut.append(r);
      if (c.ok) { good++; if (c.size >= 0) size += c.size; else unknown++; }
    }
    const sum = el('div', 'cksum', good + ' of ' + res.length + ' links work' + (good ? ' · ' + fmtSize(size) + (unknown ? ' + ' + unknown + ' of unknown size' : '') : '') + '.');
    checkOut.prepend(sum);
    if (good < res.length && good > 0) {
      const prune = button('Leave out the ones that do not work', 'small', () => {
        ta.value = res.filter((c) => c.ok).map((c) => c.url).join('\n');
        checkOut.hidden = true; preview();
      });
      prune.id = 'checkPrune';
      sum.append(' ', prune);
    }
    checkOut.hidden = false;
  });
  check.id = 'addCheck';
  const trow = el('div', 'row taddrow'); trow.append(check, tfile);
  const binfo = el('div', 'hint batchinfo'); binfo.id = 'batchInfo'; binfo.hidden = true;
  let bt = 0;
  const preview = () => {
    clearTimeout(bt);
    bt = setTimeout(async () => {
      let b; try { b = await api().BatchPreview(ta.value); } catch { return; }
      binfo.classList.toggle('bad', !!b.error);
      if (b.error) { binfo.textContent = b.error; binfo.hidden = false; return; }
      if (!b.batch) { binfo.hidden = true; return; }
      const nm = (l) => decodeURIComponent(String(l).split(/[?#]/)[0].split('/').pop() || l);
      binfo.textContent = 'This makes ' + b.count + (b.count === 1 ? ' link: ' : ' links: ') + nm(b.first) + (b.count > 1 ? '  …  ' + nm(b.last) : '');
      binfo.hidden = false;
    }, 150);
  };
  ta.addEventListener('input', preview);
  const range = el('div', 'hint', 'Many numbered files? Write the numbers as a range: photo[001-200].jpg or part[a-f].zip');
  const btns = openDialog('Add a download', [lab, ta, binfo, checkOut, hint, range, trow], [
    ['Cancel', ''],
    ['Download', 'primary', async () => {
      let lines;
      try { lines = (await api().ExpandBatch(ta.value)) || []; } catch (e) { dialogError(String(e)); return true; }
      try { batchGroups = (await api().BatchGroups(ta.value)) || {}; } catch { batchGroups = {}; }
      if (!lines.length) { dialogError('Paste a link first.'); return true; }
      let dups = [];
      try { dups = (await api().Duplicates(lines)) || []; } catch { /* older build */ }
      if (dups.length) { askDuplicates(lines, dups); return true; }
      return addLines(lines);
    }],
  ]);
  ta.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); btns[1].click(); }
  });
  if (prefill) ta.value = prefill;
  else {
    try { const clip = await api().ClipboardLink(); if (clip && !ta.value) { ta.value = clip; ta.select(); } } catch { /* clipboard not available */ }
  }
}

// Adds links from the Add box: torrents and videos go to their own boxes
// (one link) or straight in (several). true = keep the dialog open.
let batchGroups = {}; // link -> group, for links a range made (photo[001-200].jpg)
async function addLines(lines) {
  const tors = lines.filter(looksTorrent);
  if (lines.length === 1 && tors.length === 1) { closeDialog(); openTorrent(tors[0]); return true; }
  for (const l of tors) quickTorrent(l);
  lines = lines.filter((l) => !tors.includes(l));
  if (!lines.length) return false;
  const vids = [];
  for (const l of lines) { try { if (await api().IsVideoLink(l)) vids.push(l); } catch { /* older build */ } }
  if (lines.length === 1 && vids.length === 1) { closeDialog(); openVideo(vids[0]); return true; }
  for (const l of vids) quickVideo(l);
  const rest = lines.filter((l) => !vids.includes(l));
  if (!rest.length) return false;
  const r = await api().AddGrouped(rest.join('\n'), batchGroups);
  batchGroups = {};
  if (r.errors && r.errors.length) {
    dialogError(r.errors.join('\n'));
    if (r.added) toast(r.added + (r.added === 1 ? ' download added' : ' downloads added'));
    return true; // keep the dialog open to fix the rest
  }
  if (r.ids && r.ids.length) {
    filter = 'all'; setChip(); select(r.ids[0]); refreshSoon();
    if (r.ids.length > 1) toast(r.ids.length + ' downloads added');
  }
  return false;
}

const STATUS_WORDS = { done: 'finished', paused: 'paused', error: 'stopped with a problem', waiting: 'waiting', running: 'downloading', asking: 'waiting for a folder', link: 'waiting for Chrome', checking: 'being checked' };
function shortLink(l) { l = String(l || ''); return l.length > 70 ? l.slice(0, 40) + '…' + l.slice(-26) : l; }

// Some links are already in the list: show it, download again, or skip them.
function askDuplicates(lines, dups) {
  const one = dups.length === 1;
  const d = dups[0];
  const text = one
    ? '"' + (d.name || shortLink(d.link)) + '" is already in your list (' + (STATUS_WORDS[d.status] || d.status) + ').'
    : dups.length + ' of these links are already in your list.';
  const list = el('ul', 'duplist');
  for (const x of dups.slice(0, 6)) list.append(el('li', '', x.name || shortLink(x.link)));
  if (dups.length > 6) list.append(el('li', 'muted', 'and ' + (dups.length - 6) + ' more'));
  const fresh = lines.filter((l) => !dups.some((x) => x.link === l));
  const buttons = [['Cancel', '']];
  if (one && lines.length === 1) buttons.push(['Show it', '', () => { filter = 'all'; setChip(); select(d.id); render(); return false; }]);
  else if (fresh.length) buttons.push(['Skip those', '', () => addLines(fresh)]);
  buttons.push(['Download again', 'primary', () => addLines(lines)]);
  openDialog('Already in your list', one ? [el('p', '', text)] : [el('p', '', text), list], buttons);
}

// "Refresh link" (IDM: "Refresh download address"): paste a fresh link, or
// open the download's page in Chrome and click the download there again.
const canRefresh = (v) => !v.video && !v.torrent && !v.page && ['running', 'waiting', 'paused', 'error'].includes(v.status);
async function openChangeLink(id) {
  const page = await api().RefreshPage(id).catch(() => '');
  const p = el('p', '', 'When a link stops working (it ran out, or the site gives an error), give the download a fresh link to the same file. It carries on from where it stopped.');
  const l1 = el('label', '', 'Paste a fresh link'); l1.htmlFor = 'rfLink';
  const inp = el('input'); inp.type = 'text'; inp.id = 'rfLink'; inp.spellcheck = false;
  inp.placeholder = 'https://…'; // empty on purpose: the old link is the one that stopped working
  const nodes = [p, l1, inp];
  let timer = null;
  if (page) {
    const l2 = el('label', '', 'Or get it from the web page');
    const h = el('div', 'hint', 'Opens ' + page + ' in Chrome. Click the download there again; SwiftGet takes that link for this download.');
    const go = button('Open the page in Chrome', '', async () => {
      try { await api().RefreshFromPage(id); } catch (e) { dialogError(String(e)); return; }
      go.disabled = true;
      wait.hidden = false;
      clearInterval(timer);
      timer = setInterval(async () => {
        if (!$('#rfWait')) { clearInterval(timer); return; }
        const st = await api().RefreshStatus(id);
        if (st.done) { clearInterval(timer); closeDialog(); toast('Got a fresh link.'); refreshSoon(); return; }
        wait.textContent = st.looking ? 'Got a link from Chrome. Checking that it is the same file…'
          : st.error ? 'That file was a different one (' + st.error.replace(/\.$/, '') + '). It was added as its own download; click the right one.'
          : st.waiting ? 'Waiting for you to click the download in Chrome…' : 'Stopped waiting. Open the page again to try once more.';
        if (!st.waiting) { go.disabled = false; }
      }, 500);
    });
    go.id = 'rfPage';
    const wait = el('div', 'ext ok', 'Waiting for you to click the download in Chrome…'); wait.id = 'rfWait'; wait.hidden = true;
    nodes.push(l2, h, go, wait);
  }
  const btns = openDialog('Refresh link', nodes, [
    ['Cancel', '', () => { clearInterval(timer); call(api().CancelRefresh()); }],
    ['Use this link', 'primary', async () => {
      if (!inp.value.trim()) { dialogError('Paste a fresh link first.'); return true; }
      btns[1].disabled = true;
      try { await api().ChangeLink(id, inp.value); clearInterval(timer); call(api().CancelRefresh()); toast('Got a fresh link.'); return false; }
      catch (e) { dialogError(String(e)); return true; }
      finally { btns[1].disabled = false; }
    }],
  ]);
  dlgEscape = () => { clearInterval(timer); call(api().CancelRefresh()); closeDialog(); };
  inp.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); btns[1].click(); } });
}

async function openSettings() {
  const gen = dlgGen; // Settings reads a lot first; if another box opened meanwhile, it does not pop up later
  const s = await api().GetSettings();
  const dir = el('input'); dir.type = 'text'; dir.value = s.downloadDir; dir.id = 'setDir';
  const browse = button('Browse', '', async () => {
    const picked = await api().ChooseFolder(dir.value);
    if (picked) dir.value = picked;
  });
  const rowDir = el('div', 'row'); rowDir.append(dir, browse);
  const conns = el('input'); conns.type = 'number'; conns.min = 1; conns.max = 32; conns.value = s.connections; conns.id = 'setConns';
  const active = el('input'); active.type = 'number'; active.min = 1; active.max = 10; active.value = s.maxActive; active.id = 'setActive';
  const scan = el('input'); scan.type = 'checkbox'; scan.checked = s.scanFiles; scan.id = 'setScan';
  const scanLab = el('label', 'check'); scanLab.append(scan, document.createTextNode('Scan finished files with Windows Defender'));
  const l1 = el('label', '', 'Save downloads in'); l1.htmlFor = 'setDir';
  const h1 = el('div', 'hint', 'Each type of file gets its own folder inside it: Videos, Music, Pictures, Documents, Programs, Compressed, Other.');
  const l2 = el('label', '', 'Connections per file (1 to 32)'); l2.htmlFor = 'setConns';
  const h2 = el('div', 'hint', '8 is a good start. More can be faster, but some sites limit it.');
  const l3 = el('label', '', 'Downloads at the same time (1 to 10)'); l3.htmlFor = 'setActive';
  const ask = el('input'); ask.type = 'checkbox'; ask.checked = s.askWhere; ask.id = 'setAsk';
  const askLab = el('label', 'check'); askLab.append(ask, document.createTextNode('Ask where to save each new download'));
  const folders = { ...(s.folders || {}) };
  const lF = el('label', '', 'Remembered folders');
  const fList = el('div', 'folders'); fList.id = 'setFolders';
  function drawFolders() {
    const items = Object.keys(folders).sort().map((cat) => {
      const r = el('div', 'frow');
      r.append(el('b', '', cat), el('span', '', folders[cat]), button('Forget', 'small', () => { delete folders[cat]; drawFolders(); }));
      return r;
    });
    if (!items.length) items.push(el('div', 'hint', 'None yet. When you save a file somewhere new, tick "Always save … files in this folder".'));
    fList.replaceChildren(...items);
  }
  drawFolders();
  const l4 = el('label', '', 'Chrome extension');
  let vt = { ytdlp: '', ffmpeg: '', version: '', checked: '', quality: '' };
  try { vt = await api().VideoTools(); } catch { /* older build */ }
  const l5 = el('label', '', 'Videos');
  const vLine = el('div', 'ext ' + (vt.ytdlp && vt.ffmpeg ? 'ok' : 'bad'));
  vLine.id = 'setVideo';
  vLine.textContent = vt.ytdlp && vt.ffmpeg
    ? 'Ready. yt-dlp ' + (vt.version || '') + (vt.checked ? ' (last looked for an update ' + vt.checked + ')' : '') + ', ffmpeg found.'
    : 'Not ready: ' + (!vt.ytdlp ? 'yt-dlp' : 'ffmpeg') + ' was not found. Run SwiftGet-Setup.exe again: it puts it back.';
  const vRow = el('div', 'row vsetrow');
  if (vt.ytdlp) {
    const up = button('Update yt-dlp now', 'small', async () => {
      up.disabled = true; up.textContent = 'Updating…';
      try { const ver = await api().UpdateYtDlp(); toast('yt-dlp is up to date: ' + ver); up.textContent = 'Up to date'; } catch (e) { toast(String(e)); up.disabled = false; up.textContent = 'Update yt-dlp now'; }
    });
    up.id = 'setYtUpdate';
    vRow.append(up);
  }
  const qLine = el('div', 'hint');
  qLine.id = 'setVideoQuality';
  const drawQ = () => {
    qLine.replaceChildren(document.createTextNode(s.videoQuality
      ? 'Videos always download in ' + (/^\d+$/.test(s.videoQuality) ? s.videoQuality + 'p' : s.videoQuality === 'best' ? 'the best quality' : 'sound only (' + s.videoQuality.toUpperCase() + ')') + ', without asking. '
      : 'SwiftGet asks which quality for each video (it suggests the best up to 1080p).'));
    if (s.videoQuality) {
      const f = button('Ask each time', 'small', () => { s.videoQuality = ''; drawQ(); });
      f.id = 'setVideoForget';
      qLine.append(f);
    }
  };
  drawQ();
  // Speed limit, schedule, clipboard.
  const lS = el('label', '', 'Speed limit for all downloads together (KB/s)'); lS.htmlFor = 'setLimit';
  const lim = el('input'); lim.type = 'number'; lim.min = 0; lim.step = 50; lim.id = 'setLimit'; lim.placeholder = 'no limit';
  lim.value = s.speedLimit > 0 ? Math.round(s.speedLimit / 1024) : '';
  const limRow = el('div', 'setrow'); limRow.append(lim, el('span', 'muted', 'Leave empty for no limit. Torrents count too.'));
  const schedOn = el('input'); schedOn.type = 'checkbox'; schedOn.checked = !!s.scheduleOn; schedOn.id = 'setSchedOn';
  const from = el('input'); from.type = 'time'; from.id = 'setFrom'; from.value = s.scheduleFrom || '01:00'; from.setAttribute('aria-label', 'From');
  const to = el('input'); to.type = 'time'; to.id = 'setTo'; to.value = s.scheduleTo || '07:00'; to.setAttribute('aria-label', 'To');
  const schedLab = el('label', 'check'); schedLab.append(schedOn, document.createTextNode('Download only between'));
  const schedRow = el('div', 'setrow'); schedRow.append(schedLab, from, el('span', 'muted', 'and'), to);
  const lT = el('label', '', 'Schedule');
  const hT = el('div', 'hint', 'Outside these times downloads wait, and running ones stop and go on next time (nothing is lost).');
  const clipOn = el('input'); clipOn.type = 'checkbox'; clipOn.checked = !!s.watchClipboard; clipOn.id = 'setClip';
  const clipLab = el('label', 'check'); clipLab.append(clipOn, document.createTextNode('Watch the clipboard: when you copy a download link, offer it in this window'));
  const hC = el('div', 'hint', 'Nothing pops up: a small bar appears above your list, and you choose.');
  const lC = el('label', '', 'Clipboard');
  const trayOn = el('input'); trayOn.type = 'checkbox'; trayOn.checked = !s.quitOnClose; trayOn.id = 'setTray';
  const trayLab = el('label', 'check'); trayLab.append(trayOn, document.createTextNode('Closing the window keeps SwiftGet running next to the clock'));
  const hTr = el('div', 'hint', 'Downloads carry on. Click the SwiftGet icon by the clock to open the window again; right-click it to quit.');
  const lTr = el('label', '', 'When the window is closed');
  // Settings in pages: every page stays in the box (only one shows), so Save keeps them all.
  const wf = el('input'); wf.type = 'text'; wf.id = 'setWatchFolder'; wf.value = s.watchFolder || ''; wf.spellcheck = false;
  wf.placeholder = 'Empty = off'; wf.setAttribute('aria-label', 'Watch folder for .torrent files');
  const wfBrowse = button('Browse', '', async () => { const p = await api().ChooseFolder(wf.value || s.downloadDir); if (p) wf.value = p; });
  const rowWf = el('div', 'row'); rowWf.append(wf, wfBrowse);
  const lWf = el('label', '', 'Watch folder');
  const hWf = el('div', 'hint', 'A .torrent file you save or put in this folder starts by itself, with every file ticked. It is then moved into "Added" inside the folder.');
  const lTo = el('label', '', 'Sharing back');
  const hTo = el('div', 'hint', 'Each torrent shares back once: it stops when it has sent as much as it received, or after 1 hour of sharing, whichever comes first. Torrents go in ' + (s.downloadDir || 'your downloads folder') + '\\Torrents unless you pick another folder in the torrent box.');
  const lSr = el('label', '', 'Places to search');
  const srBtn = button('Open Places to search', 'small', () => { srch.tab = 'places'; openSearch(); });
  const hSr = el('div', 'hint', 'YouTube, the Internet Archive and the search plugins you added. Switch each on or off there.');
  // Unpacking and TV shows.
  let has7z = false; try { has7z = await api().HasSevenZip(); } catch { /* older build */ }
  const unzipOn = el('input'); unzipOn.type = 'checkbox'; unzipOn.checked = !!s.unzip; unzipOn.id = 'setUnzip';
  const unzipLab = el('label', 'check'); unzipLab.append(unzipOn, document.createTextNode('Unpack finished .zip, .7z and .rar files by themselves'));
  const hU = el('div', 'hint', 'They are unpacked into a folder of the same name next to them; the packed file stays. A game in parts is unpacked once, when every part is done. '
    + (has7z ? '7-Zip was found, so .7z and .rar work too.' : '.zip works now; for .7z and .rar install 7-Zip (free, from 7-zip.org).'));
  const lU = el('label', '', 'Packed files');
  const pwBox = el('textarea'); pwBox.id = 'setPasswords'; pwBox.rows = 3; pwBox.spellcheck = false;
  pwBox.value = (s.passwords || []).join('\n'); pwBox.placeholder = 'One password per line, like www.example.org';
  pwBox.setAttribute('aria-label', 'Passwords for packed files');
  const lPw = el('label', '', 'Passwords for packed files');
  const hPw = el('div', 'hint', 'Game and film packs often have a password, like the name of the site. SwiftGet tries each one (7-Zip is needed). They stay on this PC.');
  // On the desktop: full-screen games and films, the speed meter, the done message.
  const tick = (id, on, words) => {
    const i = el('input'); i.type = 'checkbox'; i.checked = on; i.id = id;
    const l = el('label', 'check'); l.append(i, document.createTextNode(words));
    return [i, l];
  };
  const [fullOn, fullLab] = tick('setFull', !s.keepOnFullScreen, 'Downloads wait while a full-screen game or film runs');
  const hFull = el('div', 'hint', 'So the game or film gets your whole internet line. They go on by themselves when it closes; nothing is lost.');
  const [autoChrome, autoChromeLab] = tick('setAutoChrome', !s.noAutoChrome, 'Start Chrome by itself when game parts wait for it');
  const hAutoChrome = el('div', 'hint', 'Chrome starts without a window; the file host pages open in one minimized window that closes when they are done. So parts keep coming while you are away.');
  const [meterOn, meterLab] = tick('setMeter', !!s.showMeter, 'Show the small speed meter on top of other windows while downloading');
  const hMeter = el('div', 'hint', 'Drag it anywhere. Double-click it to open SwiftGet; right-click it to hide it.');
  const [doneOn, doneLab] = tick('setDoneMsg', !!s.doneMessage, 'Show a Windows message when a download (or a whole group) is done');
  const hDone = el('div', 'hint', 'It appears by the clock. Windows keeps it quiet while you play or present.');
  const [soundOn, soundLab] = tick('setDoneSound', !!s.doneSound, 'Play a short sound when a download (or a whole group) is done');
  // Grab: sites whose choices are remembered.
  const recBox = el('div', 'ruleslist'); recBox.id = 'setRecipes';
  const drawRecipes = async () => {
    let list = []; try { list = (await api().Recipes()) || []; } catch { /* older build */ }
    recBox.textContent = '';
    if (!list.length) { recBox.append(el('div', 'hint', 'None yet. When you save a web page, tick "Remember these choices for <site>".')); return; }
    for (const r of list) {
      const row = el('div', 'rulerow rrec');
      const kinds = [r.text ? 'page text' : '', (r.kinds || []).length ? (r.kinds || []).join(', ') : '', r.tables ? 'tables' : '', r.offline ? 'offline copy' : ''].filter(Boolean).join(' · ');
      const t = el('div', 'rtext'); t.append(el('b', '', r.host), el('div', 'muted', kinds || 'nothing ticked'));
      row.append(t, button('Forget', 'small', async () => { await call(api().ForgetRecipe(r.host)); drawRecipes(); }));
      recBox.append(row);
    }
  };
  drawRecipes();
  const lRec = el('label', '', 'Sites with remembered choices');
  const hRec = el('div', 'hint', 'When you save a page from one of these sites, the ticks, formats and folder you chose come back by themselves.');
  // Phone: how long a link works, and what is shared now.
  const phMin = el('select'); phMin.id = 'setPhoneMin'; phMin.setAttribute('aria-label', 'How long a phone link works');
  for (const [v, w] of [[10, '10 minutes'], [30, '30 minutes'], [60, '1 hour'], [120, '2 hours'], [1440, 'a day']]) {
    const o = el('option', '', w); o.value = v; if ((s.phoneMinutes || 30) === v) o.selected = true; phMin.append(o);
  }
  const lPh = el('label', '', 'A phone link works for');
  const shareBox = el('div', 'ruleslist'); shareBox.id = 'setShares';
  const drawShares = async () => {
    let list = []; try { list = (await api().PhoneShares()) || []; } catch { /* older build */ }
    shareBox.textContent = '';
    if (!list.length) { shareBox.append(el('div', 'hint', 'Nothing is shared now. Use "Send to phone" on a finished download.')); return; }
    for (const x of list) shareBox.append(el('div', 'rulerow', x.name + ' · ' + x.minutes + ' min left'));
    shareBox.append(button('Stop sharing all', 'small', async () => { await call(api().StopPhone()); drawShares(); }));
  };
  drawShares();
  const lSh = el('label', '', 'Shared with phones now');
  // The phone as a remote.
  const lRm = el('label', '', 'Phone remote');
  const hRm = el('div', 'hint', 'Your downloads on your phone: pause, resume, limit, remove, save finished files on the phone, add links (videos and torrents with their choices), search, and When done. The phone must be on the same Wi-Fi. Only someone with the secret link can use it.');
  const rmBox = el('div', 'remotebox'); rmBox.id = 'setRemote';
  const drawRemote = async (show) => {
    rmBox.textContent = '';
    let on = false; try { on = await api().RemoteOn(); } catch { /* older build */ }
    if (!on && !show) {
      const b = button('Use the phone as a remote', 'small primary', () => drawRemote(true)); b.id = 'setRemoteOn';
      rmBox.append(b);
      return;
    }
    let info;
    try { info = await api().StartRemote(); } catch (e) { rmBox.append(el('div', 'ext bad', String(e))); return; }
    const img = el('img'); img.src = info.qr; img.alt = 'QR code of the remote link'; img.className = 'qr'; img.id = 'setRemoteQR';
    const t = el('div', 'rmtext');
    t.append(el('div', '', 'Point the phone\'s camera at this code and open the link. Keep the page as a bookmark: it works until you stop it or close SwiftGet.'));
    const l = el('div', 'muted rmlink', info.url); l.id = 'setRemoteLink';
    const off = button('Stop the remote', 'small', async () => { await call(api().StopRemote()); drawRemote(false); }); off.id = 'setRemoteOff';
    t.append(l, off);
    rmBox.append(img, t);
  };
  drawRemote(false);
  // Telegram: SwiftGet from anywhere, through the user's own bot.
  const lTg = el('label', '', 'Telegram (away from home)');
  const hTg = el('div', 'hint', 'Use SwiftGet from anywhere through your own Telegram bot: send it links or words, see the list, pause, get small files, and a message when a download is done. SwiftGet only talks out to Telegram; nothing on your router changes.');
  const tgBox = el('div', 'tgbox'); tgBox.id = 'setTg';
  const drawTg = (info, err) => {
    tgBox.textContent = '';
    if (!info) return;
    if (!info.on) {
      const steps = el('ol', 'tgsteps');
      for (const t of ['In Telegram, open @BotFather and send /newbot.', 'Give your bot any name, then a user name that ends in "bot".',
        'BotFather answers with a key like 123456789:AAH... Copy it and paste it here.']) steps.append(el('li', '', t));
      const key = el('input'); key.type = 'password'; key.id = 'tgKey'; key.placeholder = 'Bot key from @BotFather'; key.setAttribute('aria-label', 'Bot key from BotFather'); key.autocomplete = 'off';
      const go = button('Connect', 'small primary', async () => {
        go.disabled = true;
        try { drawTg(await api().SetTelegramKey(key.value)); } catch (e) { drawTg(info, String(e)); } finally { go.disabled = false; }
      }); go.id = 'tgSet';
      const r = el('div', 'tgrow'); r.append(key, go);
      tgBox.append(steps, r);
    } else if (!info.paired) {
      tgBox.append(el('div', '', 'Your bot @' + info.bot + ' is connected. Now, in Telegram, open @' + info.bot + ' and send it this code:'));
      if (info.code) { const c = el('div', 'tgcode', info.code); c.id = 'tgCode'; tgBox.append(c); } else tgBox.append(el('div', 'ext bad', 'Too many wrong codes were sent, so the code was thrown away. Make a new one.'));
      const r = el('div', 'tgrow');
      r.append(button('New code', 'small', async () => drawTg(await api().NewTelegramCode())),
        Object.assign(button('Stop and forget the bot', 'small', async () => drawTg(await api().StopTelegram())), { id: 'tgOff' }));
      tgBox.append(r);
    } else {
      const t = el('div', 'tgok', 'Paired with ' + info.chat + ' through @' + info.bot + '. Only that chat can use it.'); t.id = 'tgPaired';
      const q = el('input'); q.type = 'checkbox'; q.id = 'tgDone'; q.checked = !info.quiet;
      q.addEventListener('change', () => call(api().SetTelegramQuiet(!q.checked)));
      const ql = el('label', 'check'); ql.append(q, document.createTextNode('Tell me in Telegram when a download is done or has a problem'));
      const r = el('div', 'tgrow');
      r.append(button('Unpair', 'small', async () => drawTg(await api().UnpairTelegram())),
        Object.assign(button('Stop and forget the bot', 'small', async () => drawTg(await api().StopTelegram())), { id: 'tgOff' }));
      tgBox.append(t, ql, r);
    }
    if (err || info.error) { const e = el('div', 'ext bad', err || info.error); e.id = 'tgErr'; tgBox.append(e); }
  };
  (async () => { try { drawTg(await api().TelegramInfo()); } catch { /* older build */ } })();
  const tvOn = el('input'); tvOn.type = 'checkbox'; tvOn.checked = !!s.tvShows; tvOn.id = 'setTV';
  const tvLab = el('label', 'check'); tvLab.append(tvOn, document.createTextNode('Put TV episodes (like Show.Name.S01E02) in TV Shows\\<show name>'));
  // Sites and folders.
  const sites = (s.sites || []).map((x) => ({ ...x }));
  const rules = (s.rules || []).map((x) => ({ ...x }));
  const sitesBox = el('div', 'ruleslist'); sitesBox.id = 'setSites';
  const rulesBox = el('div', 'ruleslist'); rulesBox.id = 'setRules';
  const drawSites = () => {
    sitesBox.textContent = '';
    if (!sites.length) sitesBox.append(el('div', 'hint', 'No site has its own options.'));
    sites.forEach((x, i) => {
      const r = el('div', 'rulerow');
      const h = el('input'); h.type = 'text'; h.value = x.host; h.placeholder = 'example.com'; h.setAttribute('aria-label', 'Site'); h.className = 'rsite';
      h.addEventListener('input', () => { x.host = h.value; });
      const c = el('input'); c.type = 'number'; c.min = 1; c.max = 32; c.value = x.connections || ''; c.placeholder = 'usual'; c.setAttribute('aria-label', 'Connections for this site'); c.className = 'rconns';
      c.addEventListener('input', () => { x.connections = c.value.trim() === '' ? 0 : Number(c.value); });
      const fo = el('input'); fo.type = 'text'; fo.value = x.folder || ''; fo.placeholder = 'usual folder'; fo.setAttribute('aria-label', 'Folder for this site'); fo.className = 'rfolder';
      fo.addEventListener('input', () => { x.folder = fo.value; });
      r.append(h, c, fo, button('Browse', 'small', async () => { const p = await api().ChooseFolder(fo.value); if (p) { fo.value = p; x.folder = p; } }),
        button('✕', 'small', () => { sites.splice(i, 1); drawSites(); }));
      r.lastChild.setAttribute('aria-label', 'Remove this site');
      sitesBox.append(r);
    });
  };
  const drawRules = () => {
    rulesBox.textContent = '';
    if (!rules.length) rulesBox.append(el('div', 'hint', 'No folder rules yet.'));
    rules.forEach((x, i) => {
      const r = el('div', 'rulerow');
      const w = el('input'); w.type = 'text'; w.value = x.contains; w.placeholder = 'words in the name'; w.setAttribute('aria-label', 'Words in the file name'); w.className = 'rwords';
      w.addEventListener('input', () => { x.contains = w.value; });
      const fo = el('input'); fo.type = 'text'; fo.value = x.folder || ''; fo.placeholder = 'D:\\Downloads\\…'; fo.setAttribute('aria-label', 'Folder for these files'); fo.className = 'rfolder';
      fo.addEventListener('input', () => { x.folder = fo.value; });
      r.append(w, fo, button('Browse', 'small', async () => { const p = await api().ChooseFolder(fo.value); if (p) { fo.value = p; x.folder = p; } }),
        button('✕', 'small', () => { rules.splice(i, 1); drawRules(); }));
      r.lastChild.setAttribute('aria-label', 'Remove this rule');
      rulesBox.append(r);
    });
  };
  drawSites(); drawRules();
  // Logins: sites (and FTP servers) that need a username and password.
  let logins = []; try { logins = ((await api().Logins()) || []).map((x) => ({ host: x.host, user: x.user, pass: '', keep: !!x.hasPass, had: !!x.hasPass })); } catch { /* older build */ }
  const loginsBox = el('div', 'ruleslist'); loginsBox.id = 'setLogins';
  const drawLogins = () => {
    loginsBox.textContent = '';
    if (!logins.length) loginsBox.append(el('div', 'hint', 'No logins saved.'));
    logins.forEach((x, i) => {
      const r = el('div', 'rulerow');
      const h = el('input'); h.type = 'text'; h.value = x.host; h.placeholder = 'files.example.com'; h.setAttribute('aria-label', 'Site'); h.className = 'rsite';
      h.addEventListener('input', () => { x.host = h.value; });
      const u = el('input'); u.type = 'text'; u.value = x.user; u.placeholder = 'username'; u.setAttribute('aria-label', 'Username'); u.className = 'ruser'; u.spellcheck = false;
      u.addEventListener('input', () => { x.user = u.value; });
      const pw = el('input'); pw.type = 'password'; pw.placeholder = x.had ? 'saved (type to change)' : 'password'; pw.setAttribute('aria-label', 'Password'); pw.className = 'rpass';
      pw.autocomplete = 'new-password';
      pw.addEventListener('input', () => { x.pass = pw.value; x.keep = x.had && pw.value === ''; });
      r.append(h, u, pw, button('✕', 'small', () => { logins.splice(i, 1); drawLogins(); }));
      r.lastChild.setAttribute('aria-label', 'Remove this login');
      loginsBox.append(r);
    });
  };
  drawLogins();
  const lLo = el('label', '', 'Logins');
  const hLo = el('div', 'hint', 'For sites and FTP servers that ask for a username and password. The password is locked with Windows\' own encryption: only you, on this PC, can use it. It is never in backups. A link like ftp://name:password@server/file is saved here by itself.');
  const addLogin = button('+ Add a login', 'small', () => { logins.push({ host: '', user: '', pass: '', keep: false, had: false }); drawLogins(); loginsBox.querySelector('.rulerow:last-child .rsite').focus(); });
  addLogin.id = 'setAddLogin';
  const lSi = el('label', '', 'Sites with their own options');
  const hSi = el('div', 'hint', 'Connections: some sites are faster with more, some refuse more than 1 or 2. Folder: everything from that site goes there.');
  const addSite = button('+ Add a site', 'small', () => { sites.push({ host: '', connections: 0, folder: '' }); drawSites(); sitesBox.querySelector('.rulerow:last-child .rsite').focus(); });
  addSite.id = 'setAddSite';
  const lRu = el('label', '', 'Folder rules');
  const hRu = el('div', 'hint', 'A file whose name holds these words goes to that folder (for example "invoice" to D:\\Documents\\Invoices).');
  const addRule = button('+ Add a rule', 'small', () => { rules.push({ contains: '', folder: '' }); drawRules(); rulesBox.querySelector('.rulerow:last-child .rwords').focus(); });
  addRule.id = 'setAddRule';
  // Backup.
  const lB = el('label', '', 'Backup');
  const hB = el('div', 'hint', 'One file with your settings and your list of downloads. Keep it somewhere safe, or use it on another computer.');
  const bkRow = el('div', 'row vsetrow');
  const bk = button('Save a backup…', 'small', async () => { try { const m = await api().PickBackup(); if (m) toast(m); } catch (e) { dialogError(String(e)); } });
  bk.id = 'setBackup';
  const rs = button('Restore a backup…', 'small', async () => {
    try { const m = await api().PickRestore(); if (m) { closeDialog(); toast(m); refreshSoon(); } } catch (e) { dialogError(String(e)); }
  });
  rs.id = 'setRestore';
  bkRow.append(bk, rs);
  const hB2 = el('div', 'hint', 'Restoring uses the settings in the backup and adds the downloads you do not have in your list; unfinished ones come back paused.');
  // Updates and the welcome guide.
  const lUp = el('label', '', 'Updates');
  let ver = ''; try { ver = await api().AppVersion(); } catch { /* older build */ }
  const upLine = el('div', 'hint', 'This is SwiftGet ' + ver + '.'); upLine.id = 'setVersion';
  const upOut = el('div', 'ext'); upOut.id = 'setUpd'; upOut.hidden = true;
  const upBtn = button('Look for a newer SwiftGet', 'small', async () => {
    upBtn.disabled = true; upOut.hidden = false; upOut.className = 'ext'; upOut.textContent = 'Looking…';
    try {
      const u = await api().CheckUpdate();
      upOut.textContent = '';
      if (!u.on) {
        upOut.textContent = 'Updates are not set up yet: SwiftGet has no place online to get them from. When you get a new SwiftGet-Setup.exe, run it: it installs over this one and keeps your list and settings.';
      } else if (!u.newer) {
        upOut.className = 'ext ok'; upOut.textContent = 'You have the newest SwiftGet (' + u.current + ').';
      } else {
        upOut.className = 'ext ok';
        upOut.append(el('div', '', 'SwiftGet ' + u.latest + ' is out.' + (u.notes ? ' ' + u.notes : '')));
        const go = button('Update now', 'small primary', async () => {
          go.disabled = true; go.textContent = 'Downloading the update…';
          try { await api().InstallUpdate(); go.textContent = 'Closing to update…'; } catch (e) { go.disabled = false; go.textContent = 'Update now'; dialogError(String(e)); }
        });
        go.id = 'setUpdGo';
        upOut.append(go);
      }
    } catch (e) { upOut.className = 'ext bad'; upOut.textContent = String(e); }
    upBtn.disabled = false;
  });
  upBtn.id = 'setUpdCheck';
  const welBtn = button('Show the welcome guide again', 'small', () => { closeDialog(); setTimeout(openWelcome, 0); });
  welBtn.id = 'setWelcome';
  const tourBtn = button('Show me around', 'small', () => { closeDialog(); setTimeout(startTour, 0); });
  tourBtn.id = 'setTour';
  const updOn = el('input'); updOn.type = 'checkbox'; updOn.checked = !s.noUpdateCheck; updOn.id = 'setUpdAuto';
  const updLab = el('label', 'check'); updLab.append(updOn, document.createTextNode('Look for a newer SwiftGet once a day (it asks before it installs)'));
  const upRow = el('div', 'row'); upRow.append(upBtn, welBtn, tourBtn);
  // Problem report: the log stays on this PC; a report is made only on a press.
  const lRep = el('label', '', 'Something not working?');
  const hRep = el('div', 'hint', 'SwiftGet keeps a log on this PC of what happens: downloads that start, stop or fail and why, and crashes. It never sends it anywhere. "Make a problem report" saves it as one small file on your Desktop, to send to whoever helps you. It has the names of your downloads and the sites they came from, but no passwords, cookies or logins.');
  hRep.id = 'setRepHint';
  const repOut = el('div', 'ext ok'); repOut.id = 'setRepOut'; repOut.hidden = true;
  const repBtn = button('Make a problem report', 'small', async () => {
    repBtn.disabled = true;
    try {
      const p = await api().MakeReport();
      repOut.hidden = false; repOut.className = 'ext ok';
      repOut.textContent = 'Saved on your Desktop: ' + p.split('\\').pop();
    } catch (e) { repOut.hidden = false; repOut.className = 'ext bad'; repOut.textContent = String(e); }
    repBtn.disabled = false;
  });
  repBtn.id = 'setReport';
  const pages = [
    ['general', 'General', [l1, rowDir, h1, askLab, lF, fList, scanLab, lU, unzipLab, hU, lPw, pwBox, hPw, lC, clipLab, hC, lTr, trayLab, hTr, lUp, upLine, updLab, upRow, upOut, lRep, hRep, repBtn, repOut]],
    ['sites', 'Sites and folders', [lSi, hSi, sitesBox, addSite, lRu, hRu, rulesBox, addRule, el('label', '', 'TV shows'), tvLab, lLo, hLo, loginsBox, addLogin]],
    ['downloads', 'Downloads', [l2, conns, h2, l3, active]],
    ['desktop', 'Games and desktop', [el('label', '', 'Full-screen games and films'), fullLab, hFull, el('label', '', 'Speed meter'), meterLab, hMeter, el('label', '', 'When a download is done'), doneLab, hDone, soundLab]],
    ['grab', 'Saving pages', [lRec, hRec, recBox]],
    ['phone', 'Phone', [lRm, hRm, rmBox, lTg, hTg, tgBox, lPh, phMin, lSh, shareBox]],
    ['speed', 'Speed and times', [lS, limRow, lT, schedRow, hT]],
    ['videos', 'Videos', [l5, vLine, vRow, qLine]],
    ['torrents', 'Torrents', [lTo, hTo, lWf, rowWf, hWf]],
    ['search', 'Search', [lSr, srBtn, hSr]],
    ['chrome', 'Chrome', [l4, chromeSteps(), autoChromeLab, hAutoChrome]],
    ['backup', 'Backup', [lB, hB, bkRow, hB2]],
  ];
  const nav = el('nav', 'setnav'); nav.setAttribute('aria-label', 'Settings pages');
  const holder = el('div', 'setpages');
  const show = (k) => {
    for (const b of nav.children) { const on = b.dataset.p === k; b.classList.toggle('on', on); b.setAttribute('aria-current', on ? 'page' : 'false'); }
    for (const pg of holder.children) pg.hidden = pg.dataset.p !== k;
  };
  for (const [k, label, nodes] of pages) {
    const b = el('button', 'setnavb', label); b.type = 'button'; b.dataset.p = k; b.id = 'sp-' + k;
    b.addEventListener('click', () => show(k));
    nav.append(b);
    const pg = el('section', 'setpage'); pg.dataset.p = k; pg.append(...nodes);
    holder.append(pg);
  }
  const wrap = el('div', 'setwrap'); wrap.append(nav, holder);
  if (dlgOpen || dlgGen !== gen) return;
  openDialog('Settings', [wrap], [
    ['Cancel', ''],
    ['Save', 'primary', async () => {
      const c = parseInt(conns.value, 10), a = parseInt(active.value, 10);
      if (!(c >= 1 && c <= 32)) { dialogError('Connections must be a number from 1 to 32.'); return true; }
      if (!(a >= 1 && a <= 10)) { dialogError('Downloads at the same time must be a number from 1 to 10.'); return true; }
      const kb = lim.value.trim() === '' ? 0 : Number(lim.value);
      if (!(kb >= 0)) { dialogError('The speed limit must be a number of KB/s, or empty for no limit.'); return true; }
      try {
        await api().SetLogins(logins.map((x) => ({ host: x.host, user: x.user, pass: x.pass, keep: x.keep })));
        await api().SaveSettings({ ...s, downloadDir: dir.value, connections: c, maxActive: a, scanFiles: scan.checked, askWhere: ask.checked, folders,
          speedLimit: Math.round(kb * 1024), scheduleOn: schedOn.checked, scheduleFrom: from.value, scheduleTo: to.value, watchClipboard: clipOn.checked, quitOnClose: !trayOn.checked, noUpdateCheck: !updOn.checked,
          watchFolder: wf.value.trim(),
          noAutoChrome: !autoChrome.checked, keepOnFullScreen: !fullOn.checked, showMeter: meterOn.checked, doneMessage: doneOn.checked, doneSound: soundOn.checked,
          passwords: pwBox.value.split('\n').map((x) => x.trim()).filter(Boolean), phoneMinutes: Number(phMin.value),
          unzip: unzipOn.checked, tvShows: tvOn.checked, sites: sites.filter((x) => x.host.trim()), rules: rules.filter((x) => x.contains.trim() || x.folder.trim()) });
        refreshSoon();
        toast('Settings saved');
        return false;
      } catch (e) { dialogError(String(e)); return true; }
    }],
  ]);
  $('#dlg').classList.add('wide', 'settings');
  show('general');
}

let toastTimer = null;
function toast(msg) {
  const t = $('#toast');
  t.textContent = msg;
  t.hidden = false;
  clearTimeout(toastTimer);
  toastTimer = setTimeout(() => { t.hidden = true; }, 4000);
}

function setChip() {
  document.querySelectorAll('.chip').forEach((c) => {
    c.classList.toggle('on', c.dataset.f === filter);
    c.setAttribute('aria-selected', c.dataset.f === filter);
  });
}

// ---------- Videos ----------
function fmtDur(s) {
  s = Math.round(s || 0);
  if (!s) return '';
  const h = Math.floor(s / 3600), m = Math.floor((s % 3600) / 60), x = s % 60;
  return (h ? h + ':' + String(m).padStart(2, '0') : m) + ':' + String(x).padStart(2, '0');
}

// Several video links at once: each is added with the usual quality.
async function quickVideo(link) {
  try {
    const v = await api().LookVideo(link);
    if (v.playlist) { openVideo(link); return; }
    await api().AddVideo({ link, title: v.title, quality: v.default, subs: [], thumb: false, from: '', to: '', folder: '', remember: false, playlist: false, entries: [] });
    refreshSoon();
  } catch (e) { toast(link + ': ' + String(e)); }
}

// The video box: what the link holds, the quality, subtitles, a piece, where.
async function openVideo(link, always) {
  const wait = el('p', 'vwait', 'Asking the site about the video…');
  wait.id = 'vWait';
  const btns = openDialog('Download a video', [wait], [['Cancel', '']]);
  $('#dlg').classList.add('wide');
  dlgEscape = null;
  let v;
  try { v = await api().LookVideo(link); } catch (e) {
    if (!dlgOpen) return;
    wait.remove();
    dialogError(String(e));
    return;
  }
  if (!dlgOpen || !btns[0].isConnected) return; // closed meanwhile
  if (v.live) { drawLiveBox(link, v); return; }
  // A remembered quality: no box, it just starts.
  if (v.remembered && !v.playlist && !always) {
    try {
      await api().AddVideo({ link, title: v.title, quality: v.default, subs: [], thumb: false, from: '', to: '', folder: '', remember: false, playlist: false, entries: [] });
      closeDialog();
      const c = v.choices.find((x) => x.id === v.default);
      toast('Downloading "' + v.title + '" in ' + (c ? c.label : v.default) + '. To choose each time: Settings.');
      refreshSoon();
    } catch (e) { wait.remove(); dialogError(String(e)); }
    return;
  }
  drawVideoBox(link, v);
}

function drawVideoBox(link, v) {
  const nodes = [];
  const head = el('div', 'vhead');
  if (v.thumb) {
    const im = el('img', 'vthumb'); im.alt = ''; im.referrerPolicy = 'no-referrer'; im.src = v.thumb;
    im.addEventListener('error', () => im.remove());
    head.append(im);
  }
  const ht = el('div', 'vtitle');
  ht.append(el('b', '', v.title));
  ht.lastChild.id = 'vTitle';
  const meta = [v.channel ? 'Channel' : v.playlist ? v.entries.length + ' videos' : fmtDur(v.duration), v.uploader, v.site].filter(Boolean).join(' · ');
  ht.append(el('span', 'muted', meta));
  head.append(ht);
  nodes.push(head);

  let ticks = null;
  let secs = null; // a channel: its lists (Videos, Live, Shorts, playlists), each with ticks
  let go = null;
  const goWords = (n, lists) => { if (!go) return; go.textContent = n === 1 ? 'Download 1 video' : 'Download ' + (lists ? 'about ' : '') + n + ' videos'; go.disabled = n === 0 && !lists; };
  if (v.channel) {
    secs = v.entries.map((e) => ({ e, open: false, loading: false, err: '', list: e.entries || null, ticks: null, all: false }));
    // The channel's own uploads are ticked at first; its playlists are not (a video is often in both).
    const first = secs.find((s) => /^videos$/i.test(s.e.title)) || secs[0];
    first.all = true;
    for (const s of secs) if (s.list) s.ticks = new Set(s.all ? s.list.map((_, i) => i) : []);
    const lab = el('label', '', 'What to download');
    const hint = el('div', 'hint', 'Tick whole lists, or click the arrow next to one to tick single videos. Each list goes in a folder of its own. A video that is in two ticked lists is downloaded into both.');
    const bar = el('div', 'row vbar');
    const cnt = el('span', 'muted'); cnt.id = 'vCount';
    const tree = el('div', 'vlist vtree'); tree.id = 'vTree';
    const state = (s) => {
      if (s.ticks) return s.ticks.size === 0 ? 0 : s.ticks.size === s.list.length ? 2 : 1;
      return s.all ? 2 : 0;
    };
    const count = () => {
      let n = 0, lists = 0, unknown = false;
      for (const s of secs) {
        const st = state(s);
        if (!st) continue;
        lists++;
        if (s.ticks) n += s.ticks.size; else if (s.e.count) n += s.e.count; else unknown = true;
      }
      cnt.textContent = lists === 0 ? 'Nothing ticked' : lists + (lists === 1 ? ' list' : ' lists') + ' ticked · ' + (unknown ? 'at least ' : '') + n + (n === 1 ? ' video' : ' videos');
      goWords(n, lists > 0 && unknown);
      if (go) go.disabled = lists === 0;
    };
    const load = async (s) => {
      s.loading = true; s.err = ''; draw();
      try {
        s.list = await api().VideoListEntries(s.e.url);
        s.ticks = new Set(s.all ? s.list.map((_, i) => i) : []);
        s.e.count = s.list.length;
      } catch (err) { s.err = String(err); }
      s.loading = false; draw();
    };
    const draw = () => {
      const rows = [];
      secs.forEach((s, si) => {
        const r = el('div', 'vsec');
        const tw = el('button', 'twist' + (s.open ? ' open' : '')); tw.type = 'button';
        tw.innerHTML = '<svg viewBox="0 0 16 16" width="14" height="14" fill="none" stroke="currentColor" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M6 3.5 10.5 8 6 12.5"/></svg>';
        tw.addEventListener('click', () => { s.open = !s.open; if (s.open && !s.list && !s.loading) load(s); else draw(); });
        tw.setAttribute('aria-label', (s.open ? 'Close ' : 'Open ') + s.e.title); tw.id = 'vSecOpen' + si;
        const st = state(s);
        const c = check(st === 2, (on) => {
          if (s.list) s.ticks = new Set(on ? s.list.map((_, i) => i) : []); else s.all = on;
          draw();
        }, s.e.title);
        c.indeterminate = st === 1; c.id = 'vSec' + si;
        const lab = el('label', 'check vsecname'); lab.append(c, el('span', 'vname', s.e.title));
        const n = s.list ? s.list.length : s.e.count;
        r.append(tw, lab, el('span', 'muted', s.loading ? 'Looking…' : n ? (s.ticks && s.ticks.size && s.ticks.size < n ? s.ticks.size + ' of ' : '') + n + (n === 1 ? ' video' : ' videos') : 'playlist'));
        rows.push(r);
        if (s.open && s.err) rows.push(el('div', 'vsub ext bad', s.err));
        if (s.open && s.list) {
          s.list.forEach((e, i) => {
            const vr = el('label', 'check vrow vsub');
            vr.append(check(s.ticks.has(i), (on) => { if (on) s.ticks.add(i); else s.ticks.delete(i); draw(); }, e.title),
              el('span', 'vnum', String(i + 1).padStart(2, '0')), el('span', 'vname', e.title), el('span', 'muted', fmtDur(e.duration)));
            rows.push(vr);
          });
        }
      });
      const top = tree.scrollTop;
      tree.replaceChildren(...rows);
      tree.scrollTop = top;
      count();
    };
    const all = button('Tick all', 'small', () => { for (const s of secs) { if (s.list) s.ticks = new Set(s.list.map((_, i) => i)); else s.all = true; } draw(); }); all.id = 'vAll';
    const none = button('Tick none', 'small', () => { for (const s of secs) { if (s.list) s.ticks = new Set(); s.all = false; } draw(); }); none.id = 'vNone';
    bar.append(all, none, cnt);
    nodes.push(lab, hint, bar, tree);
    setTimeout(draw, 0);
  } else if (v.playlist) {
    ticks = new Set(v.entries.map((_, i) => i));
    const lab = el('label', '', 'Videos');
    const bar = el('div', 'row vbar');
    const cnt = el('span', 'muted'); cnt.id = 'vCount';
    const list = el('div', 'vlist'); list.id = 'vList';
    const draw = () => {
      list.replaceChildren(...v.entries.map((e, i) => {
        const r = el('label', 'check vrow');
        r.append(check(ticks.has(i), (on) => { if (on) ticks.add(i); else ticks.delete(i); count(); }, e.title),
          el('span', 'vnum', String(i + 1).padStart(2, '0')), el('span', 'vname', e.title), el('span', 'muted', fmtDur(e.duration)));
        return r;
      }));
      count();
    };
    const count = () => {
      cnt.textContent = ticks.size + ' of ' + v.entries.length + ' ticked';
      goWords(ticks.size, false);
    };
    const all = button('Tick all', 'small', () => { v.entries.forEach((_, i) => ticks.add(i)); draw(); }); all.id = 'vAll';
    const none = button('Tick none', 'small', () => { ticks.clear(); draw(); }); none.id = 'vNone';
    bar.append(all, none, cnt);
    nodes.push(lab, bar, list);
    setTimeout(draw, 0);
  }

  const ql = el('label', '', 'Quality');
  const qbox = el('div', 'vq'); qbox.id = 'vQuality';
  qbox.setAttribute('role', 'radiogroup');
  qbox.setAttribute('aria-label', 'Quality');
  let chosen = v.default;
  const folder = el('input'); folder.type = 'text'; folder.id = 'vFolder'; folder.spellcheck = false;
  let folderEdited = false;
  folder.addEventListener('input', () => { folderEdited = true; });
  const isSound = (id) => id === 'mp3' || id === 'm4a';
  const setFolder = () => { if (!folderEdited) folder.value = isSound(chosen) ? v.soundDir : v.folder; };
  for (const c of v.choices) {
    const r = el('label', 'check vqrow');
    const inp = el('input'); inp.type = 'radio'; inp.name = 'vq'; inp.value = c.id; inp.id = 'vq-' + c.id; inp.checked = c.id === chosen;
    inp.addEventListener('change', () => { chosen = c.id; setFolder(); });
    r.append(inp, el('span', '', c.label));
    if (c.size > 0) r.append(el('span', 'muted', 'about ' + fmtSize(c.size)));
    qbox.append(r);
  }
  nodes.push(ql, qbox);

  const subs = new Set();
  if (!v.playlist && v.subs.length) {
    const sl = el('label', '', 'Subtitles (saved next to the video)');
    const sb = el('div', 'vsubs'); sb.id = 'vSubs';
    for (const s of v.subs) {
      const r = el('label', 'check');
      const c = check(false, (on) => { if (on) subs.add(s.lang); else subs.delete(s.lang); }, s.name);
      c.id = 'vs-' + s.lang;
      r.append(c, document.createTextNode(s.name));
      sb.append(r);
    }
    nodes.push(sl, sb);
  }
  const extra = el('div', 'vextra');
  const thumbL = el('label', 'check');
  const thumb = check(false, () => {}, 'Also save the picture'); thumb.id = 'vThumb';
  thumbL.append(thumb, document.createTextNode('Also save the video\'s picture (thumbnail)'));
  extra.append(thumbL);
  let enSubs = null;
  if (v.playlist) {
    const l = el('label', 'check');
    enSubs = check(false, () => {}, 'English subtitles'); enSubs.id = 'vEnSubs';
    l.append(enSubs, document.createTextNode('English subtitles, where there are some'));
    extra.append(l);
  }
  nodes.push(extra);

  let from = null, to = null;
  if (!v.playlist) {
    const pl = el('label', '', 'Only a piece of it (leave empty for the whole video)');
    const prow = el('div', 'row vpiece');
    from = el('input'); from.type = 'text'; from.id = 'vFrom'; from.placeholder = 'from 0:00'; from.setAttribute('aria-label', 'From');
    to = el('input'); to.type = 'text'; to.id = 'vTo'; to.placeholder = 'to the end' + (v.duration ? ' (' + fmtDur(v.duration) + ')' : ''); to.setAttribute('aria-label', 'To');
    prow.append(from, el('span', 'muted', 'to'), to);
    nodes.push(pl, prow);
  }

  const fl = el('label', '', 'Save in'); fl.htmlFor = 'vFolder';
  const frow = el('div', 'row');
  const br = button('Browse', '', async () => { const p = await api().ChooseFolder(folder.value); if (p) { folder.value = p; folderEdited = true; } });
  frow.append(folder, br);
  setFolder();
  nodes.push(fl, frow);
  const remL = el('label', 'check small');
  const rem = check(false, () => {}, 'Remember this quality'); rem.id = 'vRemember';
  remL.append(rem, document.createTextNode('Always use this quality from now on, without asking (change it in Settings)'));
  if (!v.playlist) nodes.push(remL);

  $('#dlgBody').replaceChildren(...nodes);
  $('#dlgErr').hidden = true;
  const cancel = button('Cancel', '', closeDialog);
  go = button('Download', 'primary', async () => {
    go.disabled = true;
    const groups = secs ? secs.filter((s) => (s.ticks ? s.ticks.size > 0 : s.all)).map((s) => ({
      title: s.e.title, url: s.e.url, all: !s.ticks, entries: s.ticks ? s.list.filter((_, i) => s.ticks.has(i)) : [],
    })) : [];
    if (secs) { go.textContent = 'Adding… (big lists take a moment)'; }
    try {
      const n = await api().AddVideo({
        link, title: v.title, quality: chosen, subs: v.playlist ? (enSubs && enSubs.checked ? ['en', 'en-orig'] : []) : [...subs],
        thumb: thumb.checked, from: from ? from.value : '', to: to ? to.value : '', folder: folder.value,
        remember: rem.checked, playlist: !!v.playlist, entries: v.playlist && !secs ? v.entries.filter((_, i) => ticks.has(i)) : [], groups,
      });
      closeDialog();
      toast(n === 1 ? 'Video added' : n + ' videos added');
      filter = 'all'; setChip(); refreshSoon();
    } catch (e) { dialogError(String(e)); go.disabled = false; if (secs) go.textContent = 'Download'; }
  });
  go.id = 'vGo';
  $('#dlgBtns').replaceChildren(cancel, go);
  setTimeout(() => go.focus(), 0);
}

// ---------- Stage 6: own speed limit, when done, clipboard ----------
function openLimit(id) {
  const v = snap.downloads.find((x) => x.id === id);
  const inp = el('input'); inp.type = 'number'; inp.min = 0; inp.step = 50; inp.id = 'limitKB'; inp.placeholder = 'no limit';
  inp.value = v && v.limit > 0 ? Math.round(v.limit / 1024) : '';
  const lab = el('label', '', 'Most this download may use (KB/s)'); lab.htmlFor = 'limitKB';
  const pre = el('div', 'presets');
  for (const [t, kb] of [['No limit', 0], ['100 KB/s', 100], ['250 KB/s', 250], ['500 KB/s', 500], ['1 MB/s', 1024]]) {
    pre.append(button(t, 'small', () => { inp.value = kb ? kb : ''; }));
  }
  openDialog('Limit speed', [lab, inp, pre, el('div', 'hint', 'Leaves the rest of your internet for other things. The limit in Settings still counts for all downloads together.')], [
    ['Cancel', ''],
    ['Save', 'primary', () => {
      const kb = inp.value.trim() === '' ? 0 : Number(inp.value);
      if (!(kb >= 0)) { dialogError('Write a number of KB/s, or leave it empty for no limit.'); return true; }
      api().SetLimit(id, Math.round(kb * 1024));
      actionsKey = '';
      refreshSoon();
      return false;
    }],
  ]);
}

const AFTER = { none: 'Do nothing', close: 'Close SwiftGet', sleep: 'Put the computer to sleep', shutdown: 'Shut down the computer' };
let afterDone = 'none';
let wasBusy = false;
let doneAtArm = new Set(); // downloads already finished when "When done" was chosen
function busyCount() { return snap.downloads.filter((d) => ['running', 'waiting', 'checking', 'link'].includes(d.status)).length; }
function drawWhenDone() {
  const b = $('#btnWhenDone');
  b.innerHTML = '<svg viewBox="0 0 16 16" width="16" height="16" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" aria-hidden="true"><path d="M13 9.5A5.5 5.5 0 0 1 6.5 3a5.5 5.5 0 1 0 6.5 6.5z"/></svg>';
  if (afterDone !== 'none') b.append(el('span', 'wdw', 'Then ' + { close: 'close', sleep: 'sleep', shutdown: 'shut down' }[afterDone]));
  b.classList.toggle('armed', afterDone !== 'none');
  call(api().SetWhenDone(afterDone)); // so the phone and Telegram show it too
}
// "When done" chosen on the phone or in Telegram.
function whenDoneFromAway(kind) {
  if (!AFTER[kind]) return;
  if (kind === 'none') stopCountdown();
  afterDone = kind; wasBusy = busyCount() > 0;
  doneAtArm = new Set(snap.downloads.filter((d) => d.status === 'done').map((d) => d.id));
  drawWhenDone();
}
function openWhenDone() {
  const box = el('div', 'vq'); box.id = 'whenDone';
  box.setAttribute('role', 'radiogroup');
  let pick = afterDone;
  for (const k of Object.keys(AFTER)) {
    const r = el('label', 'check vqrow');
    const inp = el('input'); inp.type = 'radio'; inp.name = 'wd'; inp.value = k; inp.id = 'wd-' + k; inp.checked = k === pick;
    inp.addEventListener('change', () => { pick = k; });
    r.append(inp, el('span', '', AFTER[k]));
    box.append(r);
  }
  openDialog('When every download is finished', [box, el('div', 'hint', 'Only this time. You get a minute to cancel first.')], [
    ['Cancel', ''],
    ['OK', 'primary', () => {
      afterDone = pick; wasBusy = busyCount() > 0;
      doneAtArm = new Set(snap.downloads.filter((d) => d.status === 'done').map((d) => d.id));
      drawWhenDone(); return false;
    }],
  ]);
}
// Called with each new picture: everything finished -> count down, then act.
function checkWhenDone() {
  const busy = busyCount() > 0;
  // Everything is finished, and something finished since it was chosen
  // (a small file can start and end between two looks).
  const newDone = snap.downloads.some((d) => d.status === 'done' && !doneAtArm.has(d.id));
  if (afterDone !== 'none' && !cdTimer && !busy && (wasBusy || newDone)) startCountdown(afterDone);
  wasBusy = busy;
}
let cdTimer = null; // the one countdown (never two: Cancel must stop it for sure)
function stopCountdown() { clearInterval(cdTimer); cdTimer = null; }
function startCountdown(kind) {
  stopCountdown();
  let left = window.__countdown || 60;
  const num = el('div', 'countdown', String(left)); num.id = 'cdNum';
  const what = { close: 'SwiftGet closes', sleep: 'The computer goes to sleep', shutdown: 'The computer shuts down' }[kind];
  if (dlgOpen) closeDialog();
  openDialog('All downloads are finished', [el('p', '', what + ' in:'), num, el('div', 'hint', 'Press Cancel to stay.')], [
    ['Cancel', '', () => { stopCountdown(); afterDone = 'none'; drawWhenDone(); }],
    ['Do it now', 'primary', () => { stopCountdown(); go(); }],
  ]);
  dlgEscape = () => { stopCountdown(); afterDone = 'none'; drawWhenDone(); closeDialog(); };
  const go = () => { afterDone = 'none'; drawWhenDone(); call(api().DoPower(kind)); };
  cdTimer = setInterval(() => {
    if (afterDone !== kind) { stopCountdown(); return; } // cancelled
    left--;
    num.textContent = String(Math.max(left, 0));
    if (left <= 0) { stopCountdown(); closeDialog(); go(); }
  }, 1000);
}

let clipLinkNow = '';
function showClip(link) {
  clipLinkNow = link;
  let name = link;
  if (/^magnet:/i.test(link)) { const m = /[?&]dn=([^&]+)/.exec(link); name = m ? decodeURIComponent(m[1].replace(/\+/g, ' ')) : 'a torrent (magnet link)'; } else {
    try { const u = new URL(link); name = decodeURIComponent(u.pathname.split('/').pop() || u.hostname) || u.hostname; } catch { /* keep it */ }
  }
  $('#clipText').textContent = 'You copied a download link: ' + name;
  $('#clipBar').hidden = false;
}
function hideClip() { $('#clipBar').hidden = true; clipLinkNow = ''; }
async function takeClip() {
  const l = clipLinkNow; hideClip();
  if (!l) return;
  if (looksTorrent(l)) { openTorrent(l); return; }
  let vid = false;
  try { vid = await api().IsVideoLink(l); } catch { /* old build */ }
  if (vid) { openVideo(l); return; }
  const r = await api().Add(l);
  if (r.errors && r.errors.length) toast(r.errors.join(' '));
  if (r.ids && r.ids.length) { filter = 'all'; setChip(); select(r.ids[0]); refreshSoon(); }
}

// ---------- Torrents ----------
function isMagnet(l) { return /^magnet:/i.test((l || '').trim()); }
function looksTorrent(l) {
  const t = (l || '').trim();
  if (isMagnet(t)) return true;
  try { const u = new URL(t); return /^https?:$/.test(u.protocol) && /\.torrent$/i.test(u.pathname); } catch { return false; }
}
function langName(l) { return l ? l[0].toUpperCase() + l.slice(1) : ''; }

// openTorrent shows the "Download a torrent" box for a magnet link, a link to
// a .torrent file, or "saved:<hash>" (a torrent file SwiftGet already read).
async function openTorrent(link) {
  const wait = el('p', 'vwait', isMagnet(link)
    ? 'Asking the people who share this torrent for its list of files… This can take up to 3 minutes.'
    : 'Reading the torrent file…');
  wait.id = 'tWait';
  const btns = openDialog('Download a torrent', [wait], [['Cancel', '', () => { call(api().StopLookTorrent()); }]]);
  $('#dlg').classList.add('wide');
  dlgEscape = () => { call(api().StopLookTorrent()); closeDialog(); };
  let t;
  try { t = await api().LookTorrent(link); } catch (e) {
    if (!dlgOpen || !btns[0].isConnected) return;
    wait.remove();
    dialogError(String(e));
    return;
  }
  if (!dlgOpen || !btns[0].isConnected) return; // closed meanwhile
  dlgEscape = null;
  drawTorrentBox(t, null);
}

// quickTorrent adds a torrent with every file ticked (several links at once never ask).
async function quickTorrent(link) {
  try {
    const t = await api().LookTorrent(link);
    await api().AddTorrent({ infoHash: t.infoHash, want: t.files.map((f) => !f.pad), folder: '' });
    toast('Torrent added: ' + t.name);
    refreshSoon();
  } catch (e) { toast(String(e)); }
}

async function openChooseFiles(id) {
  let t;
  try { t = await api().TorrentFiles(id); } catch (e) { toast(String(e)); return; }
  openDialog('Choose files', [], [['Cancel', '']]);
  $('#dlg').classList.add('wide');
  drawTorrentBox(t, id);
}

// openWatch: play a torrent's video while it downloads (or after).
async function openWatch(id) {
  let list;
  try { list = await api().WatchList(id); } catch (e) { toast(String(e)); return; }
  refreshSoon();
  if (list.length === 1) { playIt(list[0]); return; }
  openDialog('Watch now', [], [['Cancel', '']]);
  $('#dlg').classList.add('wide');
  const box = el('div', 'wlist'); box.id = 'wList';
  for (const f of list) {
    const r = el('div', 'wrow');
    const pc = f.size > 0 ? Math.floor(f.done / f.size * 100) : 0;
    r.append(el('span', 'wname', f.path), el('span', 'muted', fmtSize(f.size) + (pc >= 100 ? ', downloaded' : ', ' + pc + '% here')));
    r.append(button('Watch', 'small', () => playIt(f)));
    box.append(r);
  }
  $('#dlgBody').replaceChildren(el('p', 'muted', 'Which one?'), box);
}

async function playIt(f) {
  const vid = document.createElement(/\.(mp3|m4a|aac|flac|wav|ogg|opus)$/i.test(f.path) ? 'audio' : 'video');
  vid.id = 'player'; vid.className = 'player'; vid.controls = true; vid.autoplay = true; vid.preload = 'auto';
  vid.src = f.url;
  const note = el('p', 'hint', 'SwiftGet gets the parts just ahead of what is playing first. Jumping far ahead can take a moment.');
  const err = el('div', 'banner warn'); err.id = 'playErr'; err.hidden = true;
  const btns = [['Close', '']];
  let vlc = false;
  try { vlc = await api().HasVLC(); } catch { /* old build */ }
  if (vlc) btns.unshift(['Open in VLC', '', async () => { try { await api().WatchInVLC(f.url); } catch (e) { toast(String(e)); } }]);
  openDialog(f.path.split('/').pop(), [vid, err, note], btns);
  $('#dlg').classList.add('wide');
  vid.addEventListener('error', () => {
    err.hidden = false;
    err.textContent = 'This kind of video cannot play inside SwiftGet.' + (vlc ? ' Press "Open in VLC".' : ' VLC media player (free, videolan.org) plays every kind; or open it when it is downloaded.');
  });
}

// drawTorrentBox: the files of a torrent as a tree of folders with ticks and
// sizes. id = a torrent already in the list ("Choose files"), else a new one.
function drawTorrentBox(t, id) {
  const files = t.files;
  const want = files.map((f) => !!f.want && !f.pad);
  const first = files.map((f) => !!f.first);
  // The tree.
  const root = { name: '', path: '', kids: new Map(), files: [] };
  files.forEach((f, i) => {
    if (f.pad) return;
    const parts = f.path.split('/');
    let n = root;
    for (let k = 0; k < parts.length - 1; k++) {
      const p = parts.slice(0, k + 1).join('/');
      if (!n.kids.has(parts[k])) n.kids.set(parts[k], { name: parts[k], path: p, kids: new Map(), files: [] });
      n = n.kids.get(parts[k]);
    }
    n.files.push(i);
  });
  const under = (n) => { const r = [...n.files]; for (const k of n.kids.values()) r.push(...under(k)); return r; };
  const shown = files.filter((f) => !f.pad).length;
  const closed = new Set();
  if (shown > 150) for (const k of root.kids.values()) if (k.kids.size || k.files.length) closed.add(k.path);
  const langs = new Set(files.filter((f) => f.lang && !f.pad).map((f) => f.lang));

  const nodes = [];
  const head = el('div', 'vtitle');
  head.append(el('b', '', t.name));
  head.lastChild.id = 'tName';
  const all = files.reduce((s, f) => s + (f.pad ? 0 : f.size), 0);
  head.append(el('span', 'muted', [shown === 1 ? '1 file' : shown + ' files', fmtSize(all), langs.size ? langs.size + ' language packs' : ''].filter(Boolean).join(' · ')));
  nodes.push(head);

  const bar = el('div', 'row vbar tbar');
  const cnt = el('span', 'muted tcount'); cnt.id = 'tCount';
  const tAll = button('Tick all', 'small', () => { want.fill(true); files.forEach((f, i) => { if (f.pad) want[i] = false; }); draw(); }); tAll.id = 'tAll';
  const tNone = button('Tick none', 'small', () => { want.fill(false); draw(); }); tNone.id = 'tNone';
  bar.append(tAll, tNone);
  if (langs.size > 1 || (langs.size === 1 && !langs.has('english'))) {
    const en = button('Only English', 'small', () => {
      files.forEach((f, i) => { if (f.lang && !f.pad) want[i] = f.lang === 'english'; });
      draw();
    });
    en.id = 'tEnglish';
    en.title = 'Untick every language pack except English';
    bar.append(en);
  }
  bar.append(cnt);
  const tree = el('div', 'ttree'); tree.id = 'tTree';
  tree.setAttribute('role', 'tree');
  nodes.push(bar, tree);

  let folder = null;
  if (!id) {
    folder = el('input'); folder.type = 'text'; folder.id = 'tFolder'; folder.spellcheck = false;
    folder.value = t.folder || '';
    const fl = el('label', '', 'Save in (a folder "' + t.name + '" is made inside)'); fl.htmlFor = 'tFolder';
    const frow = el('div', 'row');
    frow.append(folder, button('Browse', '', async () => { const p = await api().ChooseFolder(folder.value); if (p) folder.value = p; }));
    nodes.push(fl, frow);
    if (t.private) nodes.push(el('div', 'hint', 'This is a private torrent: only its own trackers are used.'));
  } else {
    nodes.push(el('div', 'hint', 'You can change the ticks while it downloads. Unticked files that were not finished are deleted when it is done.'));
  }

  function row(depth, cls) {
    const r = el('div', 'trow ' + (cls || ''));
    r.style.paddingLeft = (8 + depth * 20) + 'px';
    r.setAttribute('role', 'treeitem');
    return r;
  }
  function addFolder(n, depth, out) {
    const idx = under(n);
    if (!idx.length) return;
    const on = idx.filter((i) => want[i]).length;
    const size = idx.reduce((s, i) => s + files[i].size, 0);
    const r = row(depth, 'tfolder');
    r.dataset.path = n.path;
    const open = !closed.has(n.path);
    r.setAttribute('aria-expanded', String(open));
    const tw = el('button', 'ttwist', open ? '▾' : '▸'); tw.type = 'button';
    tw.setAttribute('aria-label', (open ? 'Close ' : 'Open ') + n.name);
    tw.addEventListener('click', () => { if (closed.has(n.path)) closed.delete(n.path); else closed.add(n.path); draw(); });
    const c = check(on === idx.length, (v) => { for (const i of idx) want[i] = v; draw(); }, n.path);
    c.indeterminate = on > 0 && on < idx.length;
    const lab = el('label', 'tname');
    lab.append(c, el('span', 'ticon', '📁'), el('span', 'tn', n.name));
    r.append(tw, lab, el('span', 'tsize muted', fmtSize(size)));
    out.push(r);
    if (open) addKids(n, depth + 1, out);
  }
  function addKids(n, depth, out) {
    const ks = [...n.kids.values()].sort((a, b) => a.name.localeCompare(b.name, undefined, { numeric: true }));
    for (const k of ks) addFolder(k, depth, out);
    const fs = [...n.files].sort((a, b) => files[a].path.localeCompare(files[b].path, undefined, { numeric: true }));
    for (const i of fs) {
      const f = files[i];
      const r = row(depth, 'tfile' + (want[i] ? '' : ' off'));
      r.dataset.path = f.path;
      const lab = el('label', 'tname');
      lab.append(check(want[i], (v) => { want[i] = v; draw(); }, f.path), el('span', 'tn', f.path.split('/').pop()));
      if (f.lang) lab.append(el('span', 'tlang', langName(f.lang)));
      r.append(el('span', 'ttwist'), lab);
      if (id && want[i] && (f.done || 0) < f.size) {
        const fb = el('button', 'tfirst' + (first[i] ? ' on' : ''), first[i] ? 'First ✓' : 'Get first');
        fb.type = 'button'; fb.setAttribute('aria-pressed', !!first[i]);
        fb.title = 'Download this file before the other ticked files';
        fb.addEventListener('click', () => { first[i] = !first[i]; draw(); });
        r.append(fb);
      }
      if (id && f.done > 0) r.append(el('span', 'tdone muted', f.done >= f.size ? 'done' : Math.floor(f.done / f.size * 100) + '%'));
      r.append(el('span', 'tsize muted', fmtSize(f.size)));
      out.push(r);
    }
  }
  function draw() {
    const top = tree.scrollTop;
    const out = [];
    addKids(root, 0, out);
    tree.replaceChildren(...out);
    tree.scrollTop = top;
    let n = 0, size = 0;
    files.forEach((f, i) => { if (want[i]) { n++; size += f.size; } });
    cnt.textContent = 'Ticked ' + n + ' of ' + shown + (shown === 1 ? ' file' : ' files') + ' · ' + fmtSize(size) + ' of ' + fmtSize(all);
    go.disabled = n === 0;
  }

  $('#dlgBody').replaceChildren(...nodes);
  $('#dlgErr').hidden = true;
  const cancel = button('Cancel', '', closeDialog);
  const go = button(id ? 'Save the ticks' : 'Download', 'primary', async () => {
    go.disabled = true;
    try {
      if (id) {
        await api().SetTorrentFiles(id, want);
        await api().SetTorrentFirst(id, first.map((v, i) => v && want[i]));
        closeDialog();
        toast('Files changed');
      } else {
        const nid = await api().AddTorrent({ infoHash: t.infoHash, want, folder: folder.value });
        closeDialog();
        toast('Torrent added: ' + t.name);
        filter = 'all'; setChip(); select(nid);
      }
      refreshSoon();
    } catch (e) { dialogError(String(e)); go.disabled = false; }
  });
  go.id = 'tGo';
  $('#dlgBtns').replaceChildren(cancel, go);
  draw();
  setTimeout(() => go.focus(), 0);
}

// ---------- Grab from page ----------
const KINDS = [
  ['text', 'Page text'], ['image', 'Pictures'], ['video', 'Videos'], ['document', 'Documents'],
  ['file', 'Other files'], ['link', 'Links'], ['table', 'Tables'],
];
let g = null; // the open Grab panel: { v, tab, items:Set, tables:Set, filter, same, hideSmall, busy }

function loadGrabPrefs() {
  const def = { formats: ['docx'], tableFormats: ['xlsx'], offline: false, depth: 1, maxPages: 20, under: true };
  try { return Object.assign(def, JSON.parse(localStorage.getItem('grabPrefs') || '{}')); } catch { return def; }
}
function saveGrabPrefs(p) { try { localStorage.setItem('grabPrefs', JSON.stringify(p)); } catch { /* not kept */ } }

// parts: "Download all game parts"; else the whole page ("Save this page").
function openGrabLink(prefill, go, parts) {
  const inp = el('input'); inp.type = 'text'; inp.id = 'grabLink'; inp.spellcheck = false;
  inp.placeholder = parts ? 'https://example.com/game-links' : 'https://example.com/article';
  inp.setAttribute('aria-label', 'Page link');
  const lab = el('label', '', parts ? 'Paste the link of the page that lists the parts.' : 'Paste the link of a web page.'); lab.htmlFor = 'grabLink';
  const hint = el('div', 'hint', parts
    ? 'SwiftGet finds every part on the page and downloads them together, so you do not click each one. If you must be logged in to see the page, open it in Chrome and click the SwiftGet button: Download all game parts.'
    : 'For pages you must be logged in to, or pages that build themselves while you watch, open the page in Chrome and click the SwiftGet button: Save this page.');
  const btns = openDialog(parts ? 'Download all game parts' : 'Save a web page', [lab, inp, hint], [
    ['Cancel', ''],
    [parts ? 'Find the parts' : 'Read the page', 'primary', async () => {
      btns[1].disabled = true; btns[1].textContent = 'Reading…';
      try {
        const v = await api().GrabPage(inp.value);
        closeDialog();
        openRead(v, parts);
        return true;
      } catch (e) {
        dialogError(String(e));
        return true;
      } finally { btns[1].disabled = false; btns[1].textContent = parts ? 'Find the parts' : 'Read the page'; }
    }],
  ]);
  inp.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); btns[1].click(); } });
  if (prefill) inp.value = prefill;
  else api().ClipboardLink().then((c) => { if (c && !inp.value) { inp.value = c; inp.select(); } }).catch(() => {});
  if (go && prefill) btns[1].click(); // from the one box: read it straight away
}

// A page was read: show its game parts, or the page. No parts on it: say so.
function openRead(v, parts) {
  if (!parts || (v.sets || []).length) { openGrab(v, parts); return; }
  const btns = openDialog('No game parts found', [
    el('p', '', 'SwiftGet found no list of parts on "' + v.title + '".'),
    el('p', 'muted', 'Use the page that lists the links of every part (like part01.rar, part02.rar). If you can see the parts in Chrome, click the SwiftGet button there: Download all game parts.'),
  ], [
    ['Close', ''],
    ['Save this page instead', 'primary', () => { closeDialog(); openGrab(v); return true; }],
  ]);
  btns[1].id = 'noPartsSave';
}

// parts: only the game parts, ready to download; else the whole page.
function openGrab(v, parts) {
  const prefs = loadGrabPrefs();
  const sets = v.sets || [];
  g = { v, tab: parts && sets.length ? 'parts' : 'text', items: new Set(), tables: new Set(), filter: '', same: false, hideSmall: true, busy: false, prefs,
    sets: sets.map((st) => ({ ticks: new Set(st.items), folder: st.folder })) };
  v.items.forEach((it, i) => {
    if (it.set) return; // parts of a game are downloaded with "Download all game parts"
    if (it.kind === 'image' ? (it.inContent && !it.small) : it.kind !== 'link') g.items.add(i);
  });
  v.tables.forEach((t, i) => g.tables.add(i));
  $('#gFolder').value = v.folder;
  g.recipe = v.recipe || null;
  g.keepRecipe = !!g.recipe;
  if (g.recipe) applyRecipe(g.recipe);
  $('#gTitle').textContent = v.title;
  $('#gTitle').title = v.title;
  const pages = (v.pages || []).length;
  $('#gSub').textContent = [v.host, pages > 1 ? pages + ' pages' : '', v.words && g.tab !== 'parts' ? v.words.toLocaleString() + ' words' : '',
    v.fromBrowser ? 'as Chrome shows it' : (v.rendered && pages <= 1 ? 'read with a hidden Chrome' : '')].filter(Boolean).join(' · ');
  $('#gSub').title = v.url;
  const note = $('#gNote');
  const notes = [];
  if (v.thin) notes.push('This page builds itself with scripts, so SwiftGet may see only part of it. For the full page, open it in Chrome and click the SwiftGet button there.');
  if (g.recipe) notes.push('Using your choices for ' + g.recipe.host + '.');
  if ((v.problems || []).length) notes.push((v.problems.length === 1 ? '1 page' : v.problems.length + ' pages') + ' could not be read: ' + v.problems.join(' · '));
  note.hidden = notes.length === 0;
  note.textContent = notes.join(' ');
  const only = g.tab === 'parts';
  const n = sets.reduce((a, st) => a + st.items.length, 0);
  $('#gHasParts').hidden = only || !n;
  $('#gHasParts').firstElementChild.textContent = 'This page has ' + n + ' game parts.';
  $('#gWhole').hidden = !only;
  $('#gTabs').hidden = only;
  $('#gFollow').hidden = only || !(v.siteLinks > 0 && pages <= 1);
  const gw = $('#gWatch');
  gw.hidden = only || pages > 1;
  gw.disabled = !!v.watched;
  gw.textContent = v.watched ? 'Watched' : 'Watch for changes';
  $('#gFoot').hidden = false;
  drawGrabOpts();
  drawGrabTabs();
  drawGrabBody();
  $('#gveil').hidden = false;
  setTimeout(() => (only ? $('#gPartsGo0') : $('#gSave')).focus(), 0);
}

function closeGrab() {
  if (g && g.job) { api().StopFollow(g.job).catch(() => {}); g.job = null; }
  if (g && g.busy) return;
  $('#gveil').hidden = true;
  g = null;
}

function itemsOf(kind) { return g.v.items.map((it, i) => [it, i]).filter(([it]) => it.kind === kind); }

function drawGrabTabs() {
  const box = $('#gTabs');
  box.textContent = '';
  for (const [k, label] of KINDS) {
    let n;
    if (k === 'text') n = g.v.blocks.length ? '' : null;
    else if (k === 'table') n = g.v.tables.length;
    else n = itemsOf(k).length;
    if (n === 0 || n === null) { if (k !== 'text') continue; }
    const b = el('button', 'chip' + (g.tab === k ? ' on' : ''));
    b.type = 'button';
    b.dataset.tab = k;
    b.setAttribute('role', 'tab');
    b.setAttribute('aria-selected', g.tab === k);
    b.append(document.createTextNode(label));
    if (k !== 'text') {
      const picked = k === 'table' ? g.tables.size : itemsOf(k).filter(([, i]) => g.items.has(i)).length;
      b.append(el('b', '', picked + '/' + n));
    }
    b.addEventListener('click', () => { g.tab = k; g.filter = ''; drawGrabTabs(); drawGrabBody(); });
    box.append(b);
  }
}

function check(checked, onChange, label) {
  const c = el('input'); c.type = 'checkbox'; c.checked = checked;
  if (label) c.setAttribute('aria-label', label);
  c.addEventListener('change', () => onChange(c.checked));
  return c;
}

function rowVisible(it) {
  if (g.same && !it.same) return false;
  if (g.hideSmall && it.kind === 'image' && it.small) return false;
  const f = g.filter.trim().toLowerCase();
  if (f && !(it.name + ' ' + (it.text || '') + ' ' + it.url).toLowerCase().includes(f)) return false;
  return true;
}

function drawGrabBar() {
  const bar = $('#gBar');
  bar.textContent = '';
  if (g.tab === 'text' || g.tab === 'table' || g.tab === 'parts') { bar.hidden = true; return; }
  bar.hidden = false;
  const f = el('input'); f.type = 'text'; f.id = 'gFilter'; f.placeholder = 'Filter by name or link'; f.value = g.filter; f.spellcheck = false;
  f.setAttribute('aria-label', 'Filter');
  f.addEventListener('input', () => { g.filter = f.value; drawGrabList(); });
  const same = el('label', 'check');
  same.append(check(g.same, (v) => { g.same = v; drawGrabList(); }), document.createTextNode('Only from ' + (g.v.host || 'this site')));
  same.id = 'gSame';
  bar.append(f, same);
  if (g.tab === 'image') {
    const small = el('label', 'check');
    small.id = 'gSmall';
    small.append(check(g.hideSmall, (v) => { g.hideSmall = v; drawGrabList(); }), document.createTextNode('Hide icons and logos'));
    bar.append(small);
  }
  const all = button('Tick all', 'small', () => setVisible(true)); all.id = 'gAll';
  const none = button('Tick none', 'small', () => setVisible(false)); none.id = 'gNone';
  const sp = el('span', 'gap');
  bar.append(sp, all, none);
}

function setVisible(on) {
  for (const [it, i] of itemsOf(g.tab)) {
    if (!rowVisible(it)) continue;
    if (on) g.items.add(i); else g.items.delete(i);
  }
  drawGrabList();
  drawGrabTabs();
  drawGrabSum();
}

function drawGrabBody() {
  drawGrabBar();
  $('#gFoot').hidden = g.tab === 'parts';
  if (g.tab === 'parts') { drawGrabParts(); return; }
  if (g.tab === 'text') drawGrabText();
  else if (g.tab === 'table') drawGrabTables();
  else drawGrabList();
  drawGrabSum();
}

function thumbFor(it) {
  const box = el('span', 'gthumb');
  const src = it.kind === 'image' ? (it.thumb || it.url) : it.thumb;
  if (src) {
    const im = el('img');
    im.loading = 'lazy'; im.alt = ''; im.referrerPolicy = 'no-referrer'; im.src = src;
    im.addEventListener('error', () => im.remove());
    box.append(im);
  } else {
    box.textContent = { video: '▶', document: 'DOC', file: 'FILE', link: '↗' }[it.kind] || '';
  }
  return box;
}

function drawGrabList() {
  const body = $('#gBody');
  body.textContent = '';
  const list = el('div', 'glist');
  let shown = 0;
  for (const [it, i] of itemsOf(g.tab)) {
    if (!rowVisible(it)) continue;
    shown++;
    const r = el('label', 'grow');
    r.dataset.i = i;
    r.title = it.url;
    const c = check(g.items.has(i), (v) => { if (v) g.items.add(i); else g.items.delete(i); drawGrabTabs(); drawGrabSum(); }, it.name);
    const txt = el('span', 'gtxt');
    const name = el('span', 'gname', it.kind === 'link' ? (it.text || it.url) : it.name);
    const meta = el('span', 'gmeta');
    const bits = [];
    if (it.kind === 'link') bits.push(it.url);
    else { if (it.text && it.text !== it.name) bits.push(it.text); bits.push(it.host); }
    meta.textContent = bits.join(' · ');
    txt.append(name, meta);
    const tags = el('span', 'gtags');
    if (it.inContent) tags.append(el('i', 'tag', 'in the text'));
    if (it.small) tags.append(el('i', 'tag', 'icon'));
    if (!it.same) tags.append(el('i', 'tag', 'other site'));
    r.append(c, thumbFor(it), txt, tags);
    list.append(r);
  }
  if (!shown) list.append(el('div', 'gempty', 'Nothing matches. Clear the filter or untick the options above.'));
  body.append(list);
}

// ---------- Game parts: download all parts of a set at once ----------
const LANG = /(english|french|german|spanish|italian|russian|polish|portuguese|brazil|japanese|chinese|korean|turkish|arabic|czech|hungarian|dutch|swedish|ukrainian|thai|latam|mexican)/i;

function drawGrabParts() {
  const body = $('#gBody');
  body.textContent = '';
  const box = el('div', 'gparts');
  box.id = 'gParts';
  g.v.sets.forEach((st, si) => {
    const t = g.sets[si];
    const card = el('div', 'gcard gset');
    card.dataset.set = si;
    const head = el('div', 'gsethead');
    const title = el('div', 'gtxt');
    const parts = st.items.filter((i) => !/^fg-(optional|selective)/i.test(g.v.items[i].name)).length;
    const extras = st.items.length - parts;
    title.append(el('span', 'gname', st.name),
      el('span', 'gmeta', parts + ' parts' + (extras ? ' + ' + extras + ' extras' : '') + ' on ' + st.host));
    head.append(title);
    card.append(head);
    if (st.hostPage) {
      card.append(el('p', 'muted', 'Each part is a page on ' + st.host + ' with a wait and a download button. SwiftGet opens the pages one after another in your Chrome, in the background, presses the free download buttons for you and downloads the files here. If a page asks "are you a person?", SwiftGet tells you and waits.'));
    }
    if (st.backups && st.backups.length) {
      const bk = el('p', 'muted gback', 'Also on ' + st.backups.join(', ') + '. If a part does not work on ' + st.host + ', SwiftGet gets that part from there by itself.');
      bk.id = 'gBackups' + si;
      card.append(bk);
    }
    const bar = el('div', 'gbar');
    const all = button('Tick all', 'small', () => { st.items.forEach((i) => t.ticks.add(i)); drawGrabParts(); });
    all.id = 'gPartsAll';
    const none = button('Tick none', 'small', () => { t.ticks.clear(); drawGrabParts(); });
    none.id = 'gPartsNone';
    bar.append(all, none);
    const langs = st.items.filter((i) => LANG.test(g.v.items[i].name));
    if (langs.length > 1) {
      const en = button('Only English (untick other languages)', 'small', () => {
        for (const i of langs) { if (/english/i.test(g.v.items[i].name)) t.ticks.add(i); else t.ticks.delete(i); }
        drawGrabParts();
      });
      en.id = 'gPartsEnglish';
      bar.append(en);
    }
    card.append(bar);
    const list = el('div', 'glist gsetlist');
    for (const i of st.items) {
      const it = g.v.items[i];
      const r = el('label', 'grow');
      r.dataset.i = i;
      r.title = it.url;
      const c = check(t.ticks.has(i), (v) => { if (v) t.ticks.add(i); else t.ticks.delete(i); drawPartsSum(si); }, it.name);
      const txt = el('span', 'gtxt');
      txt.append(el('span', 'gname', it.name));
      const tags = el('span', 'gtags');
      if (/^fg-optional/i.test(it.name)) tags.append(el('i', 'tag', 'optional'));
      else if (/^fg-selective/i.test(it.name)) tags.append(el('i', 'tag', 'language / pick'));
      r.append(c, txt, tags);
      list.append(r);
    }
    card.append(list);
    const save = el('div', 'gsave');
    const lab = el('label', '', 'Save in');
    const inp = el('input'); inp.type = 'text'; inp.spellcheck = false; inp.value = t.folder; inp.id = 'gSetFolder' + si;
    lab.htmlFor = inp.id;
    inp.addEventListener('input', () => { t.folder = inp.value; });
    const br = button('Browse', '', async () => { const p = await api().ChooseFolder(inp.value); if (p) { inp.value = p; t.folder = p; } });
    save.append(lab, inp, br);
    card.append(save);
    const end = el('div', 'gend');
    const sum = el('div', 'gsum'); sum.id = 'gPartsSum' + si;
    const go = button('', 'primary', () => downloadSet(si, go));
    go.id = 'gPartsGo' + si;
    go.dataset.go = si;
    end.append(sum, go);
    card.append(end);
    box.append(card);
  });
  body.append(box);
  g.v.sets.forEach((_, si) => drawPartsSum(si));
}

function drawPartsSum(si) {
  const n = g.sets[si].ticks.size;
  const sum = $('#gPartsSum' + si);
  const go = $('#gPartsGo' + si);
  if (!sum || !go) return;
  sum.textContent = n ? n + ' of ' + g.v.sets[si].items.length + ' ticked.' : 'Nothing ticked yet.';
  go.textContent = 'Download ' + (n === 1 ? '1 part' : n + ' parts');
  go.disabled = n === 0;
}

async function downloadSet(si, go) {
  if (!g || g.busy) return;
  const st = g.v.sets[si];
  const t = g.sets[si];
  g.busy = true;
  go.disabled = true;
  try {
    const n = await api().DownloadSet(g.v.id, si, [...t.ticks], t.folder);
    const info = st.hostPage ? await api().PartsStatus().catch(() => ({})) : {};
    showPartsResult(st, n, t.folder, st.hostPage && !info.chrome);
  } catch (e) {
    toast(String(e));
    go.disabled = false;
  } finally {
    if (g) g.busy = false;
  }
}

function showPartsResult(st, n, folder, noChrome) {
  $('#gTabs').textContent = '';
  $('#gBar').hidden = true;
  $('#gFoot').hidden = true;
  $('#gWhole').hidden = true;
  $('#gFollow').hidden = true;
  const body = $('#gBody');
  body.textContent = '';
  const box = el('div', 'gresult');
  box.id = 'gPartsResult';
  box.append(el('h4', '', n + (n === 1 ? ' part' : ' parts') + ' of ' + st.name + ' added'));
  box.append(el('p', 'muted', 'In ' + folder));
  if (st.hostPage) {
    box.append(el('p', '', 'They download in order, a few at a time. Each part\'s page opens in your Chrome in the background and closes by itself. Links that run out are fetched again, and the download carries on.'));
    if (noChrome) box.append(banner('warn', 'Chrome with the SwiftGet extension is not connected yet. Open Chrome: the parts start by themselves. (If they do not, open chrome://extensions and press Reload on SwiftGet.)'));
  }
  box.append(el('p', 'muted', 'When all parts are there, open the folder and run setup.exe (for FitGirl repacks).'));
  const end = el('div', 'gend');
  const done = button('Done', 'primary', closeGrab);
  done.id = 'gDone';
  end.append(done);
  box.append(end);
  body.append(box);
  setTimeout(() => done.focus(), 0);
}

// ---------- parts waiting for Chrome (main window) ----------
let partsTimer = null;
let lastNeedYou = '';
const setsBusy = new Set(); // sets seen downloading since the window opened
const setsTold = new Set();
// When every part of a game is downloaded: say so, with the folder to open.
function watchSets() {
  const by = new Map();
  for (const v of snap.downloads) if (v.set) { if (!by.has(v.set)) by.set(v.set, []); by.get(v.set).push(v); }
  for (const [name, list] of by) {
    // Only a game's parts (from file host pages) and playlists get this bar; other groups show it in their row.
    const vids = list.every((v) => v.video);
    if (list.length < 2 || !(vids || list.some((v) => v.page))) continue;
    const open = list.some((v) => v.status !== 'done' && v.status !== 'error');
    if (open) { setsBusy.add(name); setsTold.delete(name); continue; }
    if (!setsBusy.has(name) || setsTold.has(name)) continue;
    setsTold.add(name);
    setsBusy.delete(name);
    const bad = list.filter((v) => v.status === 'error').length;
    const ok = list.length - bad;
    const box = $('#setDone');
    box.className = 'banner ' + (bad ? 'warn' : 'good') + ' partsbar setdone';
    box.textContent = '';
    const word = vids ? 'videos' : 'parts';
    box.append(el('span', '', bad
      ? name + ': ' + ok + ' of ' + list.length + ' ' + word + ' downloaded; ' + bad + (bad === 1 ? ' has' : ' have') + ' a problem (see Problems).'
      : 'All ' + list.length + ' ' + word + ' of ' + name + ' are downloaded.' + (vids ? '' : ' Open the folder and run setup.exe to install it.')));
    const first = list.find((v) => v.status === 'done');
    if (first) { const o = button('Open folder', 'small', () => call(api().OpenFolder(first.id))); o.id = 'setDoneOpen'; box.append(o); }
    const x = button('OK', 'small', () => { box.hidden = true; });
    box.append(x);
    box.hidden = false;
  }
}

function watchParts() {
  watchSets();
  const waiting = snap.downloads.filter((v) => v.status === 'link');
  const bar = $('#partsBar');
  if (!waiting.length) { bar.hidden = true; lastNeedYou = ''; return; }
  if (partsTimer) return;
  partsTimer = setTimeout(async () => {
    partsTimer = null;
    let info = {};
    try { info = await api().PartsStatus(); } catch { /* ignore */ }
    const still = snap.downloads.filter((v) => v.status === 'link').length;
    if (!still) { bar.hidden = true; return; }
    if (info.needYou) {
      bar.className = 'banner warn partsbar';
      bar.textContent = 'Chrome needs you: ' + info.needYou;
      if (info.needYou !== lastNeedYou) { lastNeedYou = info.needYou; toast('Chrome needs you: a page asks if you are a person.'); }
    } else if (!info.chrome) {
      bar.className = 'banner info partsbar';
      bar.textContent = still + (still === 1 ? ' part waits' : ' parts wait') + ' for Chrome. Open Chrome (with the SwiftGet extension) and they start by themselves.';
      lastNeedYou = '';
    } else {
      bar.hidden = true;
      lastNeedYou = '';
      return;
    }
    bar.hidden = false;
  }, 1000);
}

function runsNode(runs) {
  const f = document.createDocumentFragment();
  for (const r of runs || []) {
    const parts = String(r.t).split('\n');
    parts.forEach((p, k) => {
      if (k) f.append(el('br'));
      let n = document.createTextNode(p);
      if (r.c) { const c = el('code'); c.append(n); n = c; }
      if (r.b) { const b = el('b'); b.append(n); n = b; }
      if (r.i) { const i = el('i'); i.append(n); n = i; }
      if (r.href) { const a = el('span', 'glink'); a.title = r.href; a.append(n); n = a; }
      f.append(n);
    });
  }
  return f;
}

function tablePreview(t) {
  const wrap = el('div', 'gtable');
  const tb = el('table');
  (t.preview || []).forEach((row, ri) => {
    const tr = el('tr');
    for (const c of row) tr.append(el(ri === 0 && t.header ? 'th' : 'td', '', c));
    tb.append(tr);
  });
  wrap.append(tb);
  if (t.rows > (t.preview || []).length) wrap.append(el('div', 'gmore', '… ' + (t.rows - t.preview.length) + ' more rows'));
  return wrap;
}

function drawGrabText() {
  const body = $('#gBody');
  body.textContent = '';
  const doc = el('article', 'gdoc');
  doc.id = 'gDoc';
  if (!g.v.blocks.length) doc.append(el('p', 'muted', 'SwiftGet found no main text on this page.'));
  for (const b of g.v.blocks) {
    let n;
    switch (b.kind) {
      case 'heading': n = el('h' + Math.min(Math.max(b.level || 2, 1), 4)); n.append(runsNode(b.runs)); break;
      case 'para': n = el('p'); n.append(runsNode(b.runs)); break;
      case 'quote': n = el('blockquote'); n.append(runsNode(b.runs)); break;
      case 'item': n = el('div', 'gli' + (b.ordered ? ' ol' : '')); n.style.marginLeft = ((b.level || 1) * 18) + 'px'; n.append(runsNode(b.runs)); break;
      case 'code': n = el('pre', '', b.text); break;
      case 'rule': n = el('hr'); break;
      case 'image': {
        n = el('figure');
        const im = el('img'); im.loading = 'lazy'; im.alt = b.alt || ''; im.referrerPolicy = 'no-referrer'; im.src = b.src;
        im.addEventListener('error', () => { im.replaceWith(el('span', 'gmissing', 'Picture: ' + (b.alt || b.src))); });
        n.append(im);
        if (b.caption) n.append(el('figcaption', '', b.caption));
        break;
      }
      case 'table': n = g.v.tables[b.table] ? tablePreview(g.v.tables[b.table]) : null; break;
    }
    if (n) doc.append(n);
  }
  body.append(doc);
}

function drawGrabTables() {
  const body = $('#gBody');
  body.textContent = '';
  const list = el('div', 'gtables');
  g.v.tables.forEach((t, i) => {
    const card = el('div', 'gcard');
    const head = el('label', 'check');
    head.append(check(g.tables.has(i), (v) => { if (v) g.tables.add(i); else g.tables.delete(i); drawGrabTabs(); drawGrabSum(); }, 'Table ' + (i + 1)),
      document.createTextNode((t.caption || 'Table ' + (i + 1)) + ' · ' + t.rows + ' rows × ' + t.cols + ' columns'));
    card.append(head, tablePreview(t));
    list.append(card);
  });
  body.append(list);
}

function drawGrabOpts() {
  const box = $('#gOpts');
  box.textContent = '';
  const fmt = (key, list, value, label, disabled, why) => {
    const l = el('label', 'check');
    const c = check(g.prefs[list].includes(value), (on) => {
      const a = g.prefs[list].filter((x) => x !== value);
      if (on) a.push(value);
      g.prefs[list] = a;
      saveGrabPrefs(g.prefs);
      drawGrabSum();
    }, label);
    c.id = key;
    if (disabled) { c.disabled = true; c.checked = false; l.title = why; }
    l.append(c, document.createTextNode(label));
    return l;
  };
  const t = el('span', 'glab', 'Page text as');
  box.append(t, fmt('gfDocx', 'formats', 'docx', 'Word'), fmt('gfPdf', 'formats', 'pdf', 'PDF', !g.v.canPdf, 'Needs Chrome or Microsoft Edge'), fmt('gfMd', 'formats', 'md', 'Markdown'));
  if (g.v.tables.length) {
    box.append(el('span', 'glab', 'Tables as'), fmt('gfXlsx', 'tableFormats', 'xlsx', 'Excel'), fmt('gfCsv', 'tableFormats', 'csv', 'CSV'));
  }
  const off = el('label', 'check');
  off.title = 'The pages with their pictures and look, to open in a browser without internet';
  const oc = check(!!g.prefs.offline, (on) => { g.prefs.offline = on; saveGrabPrefs(g.prefs); drawGrabSum(); }, 'Offline copy');
  oc.id = 'gfOffline';
  off.append(oc, document.createTextNode('Offline copy'));
  box.append(el('span', 'glab', 'Also'), off);
  if (g.v.host) {
    const rl = el('label', 'check');
    rl.title = 'The next page you save from this site starts with the same ticks, formats and folder';
    const rc = check(!!g.keepRecipe, (on) => { g.keepRecipe = on; }, 'Remember these choices for ' + g.v.host);
    rc.id = 'gfRecipe';
    rl.append(rc, document.createTextNode('Remember these choices for ' + g.v.host));
    box.append(rl);
  }
}

function grabPlan() {
  const counts = {};
  for (const i of g.items) { const k = g.v.items[i].kind; counts[k] = (counts[k] || 0) + 1; }
  const formats = g.prefs.formats.filter((f) => f !== 'pdf' || g.v.canPdf);
  const text = g.v.blocks.length > 0 && formats.length > 0;
  const tables = g.prefs.tableFormats.length ? [...g.tables] : [];
  return { counts, formats, text, tables, offline: !!g.prefs.offline };
}

function drawGrabSum() {
  const p = grabPlan();
  const names = { image: ['picture', 'pictures'], video: ['video', 'videos'], document: ['document', 'documents'], file: ['file', 'files'], link: ['link', 'links'] };
  const bits = [];
  if (p.text) bits.push('the page text');
  for (const k of ['image', 'video', 'document', 'file', 'link']) {
    const n = p.counts[k] || 0;
    if (n) bits.push(n + ' ' + names[k][n === 1 ? 0 : 1]);
  }
  if (p.tables.length) bits.push(p.tables.length + (p.tables.length === 1 ? ' table' : ' tables'));
  if (p.offline) { const n = Math.max(1, (g.v.pages || []).length); bits.push('an offline copy of ' + (n === 1 ? 'the page' : n + ' pages')); }
  $('#gSum').textContent = bits.length ? 'Will save ' + bits.join(', ') + '.' : 'Nothing ticked yet.';
  $('#gSave').disabled = bits.length === 0;
}

async function doGrabSave() {
  if (!g || g.busy) return;
  const p = grabPlan();
  const choice = { folder: $('#gFolder').value, items: [...g.items], text: p.text, formats: p.formats, tables: p.tables, tableFormats: g.prefs.tableFormats, offline: p.offline };
  const recipe = g.keepRecipe ? recipeNow() : null;
  const hadRecipe = !!g.recipe, host = g.v.host;
  g.busy = true;
  $('#gSave').disabled = true; $('#gSave').textContent = 'Saving…'; $('#gCancel').disabled = true;
  const id = g.v.id;
  try {
    if (recipe) await api().SaveRecipe(recipe);
    else if (hadRecipe) await api().ForgetRecipe(host);
  } catch (e) { toast(String(e)); }
  showSaving(id);
  try {
    const r = await api().SaveGrab(id, choice);
    if (g) g.saving = false;
    showGrabResult(r);
  } catch (e) {
    toast(String(e));
    if (g) { g.saving = false; drawGrabTabs(); drawGrabBody(); $('#gFoot').hidden = false; }
  } finally {
    if (g) { g.busy = false; g.saving = false; $('#gSave').textContent = 'Save'; $('#gCancel').disabled = false; }
  }
}

// While saving: what is being made and how far it is, with a Stop button.
function showSaving(id) {
  g.saving = true;
  $('#gHasParts').hidden = true;
  $('#gTabs').textContent = '';
  $('#gBar').hidden = true;
  $('#gFoot').hidden = true;
  $('#gFollow').hidden = true;
  const body = $('#gBody');
  body.textContent = '';
  const box = el('div', 'gfollow');
  box.id = 'gSaving';
  const stage = el('p', 'gcount'); stage.id = 'gSaveStage'; stage.textContent = 'Starting…';
  const bar = el('div', 'gpbar'); const fill = el('i'); bar.append(fill);
  const hint = el('p', 'muted', 'Files and videos go to your download list; the rest is saved now. Big sites take a while.');
  const end = el('div', 'gend');
  const stop = button('Stop and keep what is saved', '', () => { api().StopSave(id).catch(() => {}); stop.disabled = true; stop.textContent = 'Stopping…'; });
  stop.id = 'gSaveStop';
  end.append(stop);
  box.append(el('h4', '', 'Saving…'), stage, bar, hint, end);
  body.append(box);
  const tick = async () => {
    if (!g || !g.saving || g.v.id !== id) return;
    try {
      const p = await api().SaveStatus(id);
      if (!g || !g.saving) return;
      stage.textContent = p.total > 1 ? p.stage + ': ' + p.done + ' of ' + p.total : (p.stage || 'Starting') + '…';
      fill.style.width = (p.total ? Math.round(100 * p.done / p.total) : 0) + '%';
    } catch { /* finished meanwhile */ }
    setTimeout(tick, 300);
  };
  tick();
}

function showGrabResult(r) {
  $('#gTabs').textContent = '';
  $('#gBar').hidden = true;
  $('#gFoot').hidden = true;
  const body = $('#gBody');
  body.textContent = '';
  const box = el('div', 'gresult');
  box.id = 'gResult';
  box.append(el('h4', '', r.problems.length && !r.saved.length && !r.queued ? 'Nothing could be saved' : 'Saved'));
  box.append(el('p', 'muted', 'In ' + r.folder));
  if (r.queued) box.append(el('p', '', r.queued + (r.queued === 1 ? ' file was' : ' files were') + ' added to your downloads. You can follow them in the list.'));
  if (r.start) {
    const o = button('Open the offline copy', 'link', () => call(api().OpenGrabFile(r.start)));
    o.id = 'gOpenOffline';
    const pp = el('p'); pp.append(o); box.append(pp);
  }
  const docs = r.saved.filter((f) => !/Sources\.csv$/i.test(f) && f !== r.start);
  if (docs.length) {
    const ul = el('ul', 'gfiles');
    for (const f of docs) {
      const li = el('li');
      const name = f.slice(r.folder.length + 1);
      const b = button(name, 'link', () => call(api().OpenGrabFile(f)));
      li.append(b);
      ul.append(li);
    }
    box.append(ul);
  }
  for (const pr of r.problems) box.append(banner('warn', pr));
  const end = el('div', 'gend');
  const open = button('Open folder', '', () => call(api().OpenGrabFolder(r.folder)));
  open.id = 'gOpenFolder';
  const done = button('Done', 'primary', closeGrab);
  done.id = 'gDone';
  end.append(open, done);
  box.append(end);
  body.append(box);
  setTimeout(() => done.focus(), 0);
}

// ---------- Follow links ----------
function openFollow() {
  if (!g || g.busy) return;
  g.tab = 'follow';
  $('#gHasParts').hidden = true;
  $('#gTabs').textContent = '';
  $('#gBar').hidden = true;
  $('#gFoot').hidden = true;
  $('#gFollow').hidden = true;
  const body = $('#gBody');
  body.textContent = '';
  const box = el('div', 'gfollow');
  box.id = 'gFollowBox';
  box.append(el('h4', '', 'Follow links'),
    el('p', 'muted', 'SwiftGet also reads the pages of ' + (g.v.host || 'this site') + ' that this page links to, and puts everything it finds together. Links to other sites and links like "Log out" are never followed.'));
  const depths = [[1, 'The pages this page links to'], [2, 'Also the pages those link to'], [3, 'One step further']];
  const dl = el('div', 'gdepth');
  dl.setAttribute('role', 'radiogroup');
  dl.setAttribute('aria-label', 'How far');
  for (const [d, text] of depths) {
    const l = el('label', 'check');
    const r = el('input'); r.type = 'radio'; r.name = 'gDepth'; r.value = d; r.id = 'gDepth' + d; r.checked = g.prefs.depth === d;
    r.addEventListener('change', () => { g.prefs.depth = d; saveGrabPrefs(g.prefs); });
    l.append(r, document.createTextNode(text));
    dl.append(l);
  }
  const max = el('input'); max.type = 'number'; max.id = 'gMax'; max.min = 1; max.max = 200; max.value = g.prefs.maxPages;
  max.setAttribute('aria-label', 'At most this many pages');
  const maxRow = el('label', 'gmaxrow'); maxRow.append(document.createTextNode('At most'), max, document.createTextNode('pages (up to 200)'));
  box.append(el('div', 'glab', 'How far'), dl, maxRow);
  let underBox = null;
  if (g.v.under) {
    underBox = check(g.prefs.under, (on) => { g.prefs.under = on; saveGrabPrefs(g.prefs); }, 'Only pages under');
    underBox.id = 'gUnder';
    const l = el('label', 'check gunder');
    const code = el('code', '', g.v.under);
    l.append(underBox, document.createTextNode('Only pages under '), code);
    box.append(l);
  }
  if (g.v.canRender) box.append(el('p', 'muted small', 'Pages that build themselves with scripts are opened in a hidden Chrome first (a little slower).'));
  const end = el('div', 'gend');
  const back = button('Back', '', () => { g.tab = 'text'; $('#gFoot').hidden = false; $('#gFollow').hidden = false; $('#gHasParts').hidden = !(g.v.sets || []).length; drawGrabTabs(); drawGrabBody(); });
  back.id = 'gFollowBack';
  const go = button('Start', 'primary', () => startFollow(Number(max.value), underBox ? underBox.checked : false));
  go.id = 'gFollowStart';
  end.append(back, go);
  box.append(end);
  body.append(box);
  setTimeout(() => go.focus(), 0);
}

async function startFollow(maxPages, under) {
  if (!Number.isInteger(maxPages) || maxPages < 1 || maxPages > 200) { toast('Choose between 1 and 200 pages.'); $('#gMax').focus(); return; }
  g.prefs.maxPages = maxPages; saveGrabPrefs(g.prefs);
  const opts = { depth: g.prefs.depth, maxPages, under: under ? g.v.under : '' };
  let job;
  try { job = await api().StartFollow(g.v.id, opts); } catch (e) { toast(String(e)); return; }
  g.job = job;
  const body = $('#gBody');
  body.textContent = '';
  const box = el('div', 'gfollow');
  box.id = 'gProgress';
  const head = el('h4', '', 'Reading pages…');
  const count = el('p', 'gcount'); count.id = 'gCount';
  const bar = el('div', 'gpbar'); const fill = el('i'); bar.append(fill);
  const cur = el('p', 'muted gcur'); cur.id = 'gCurrent';
  const end = el('div', 'gend');
  const stop = button('Stop and keep what was read', '', () => { api().StopFollow(job).catch(() => {}); stop.disabled = true; stop.textContent = 'Stopping…'; });
  stop.id = 'gStop';
  end.append(stop);
  box.append(head, count, bar, cur, end);
  body.append(box);
  const tick = async () => {
    if (!g || g.job !== job) return;
    let s;
    try { s = await api().FollowStatus(job); } catch (e) { toast(String(e)); return; }
    if (!g || g.job !== job) return;
    count.textContent = 'Read ' + s.read + ' of ' + s.planned + (s.planned === 1 ? ' page' : ' pages') + (s.failed ? ' · ' + s.failed + ' could not be read' : '');
    fill.style.width = Math.round(100 * s.read / Math.max(1, s.planned)) + '%';
    cur.textContent = s.current || '';
    if (!s.done) { setTimeout(tick, 300); return; }
    g.job = null;
    if (s.error) { toast(s.error); return; }
    const v = await api().GetGrab(s.result);
    openGrab(v);
  };
  tick();
}

// ---------- wiring ----------
// ---------- Site recipes (choices remembered per site) ----------
function parentOf(p) { const i = Math.max(p.lastIndexOf('\\'), p.lastIndexOf('/')); return i > 0 ? p.slice(0, i) : p; }
function baseOf(p) { const i = Math.max(p.lastIndexOf('\\'), p.lastIndexOf('/')); return i >= 0 ? p.slice(i + 1) : p; }
const KIND_WORDS = { image: 'Pictures', video: 'Videos', document: 'Documents', file: 'Other files', link: 'Links' };
const FORMAT_WORDS = { docx: 'Word', pdf: 'PDF', md: 'Markdown', xlsx: 'Excel', csv: 'CSV' };

// Ticks what the site's recipe says.
function applyRecipe(r) {
  g.items.clear();
  g.same = !!r.sameSite; g.hideSmall = !!r.hideSmall;
  g.v.items.forEach((it, i) => {
    if (it.set || !(r.kinds || []).includes(it.kind)) return;
    if (g.same && !it.same) return;
    if (g.hideSmall && it.kind === 'image' && it.small) return;
    g.items.add(i);
  });
  g.prefs = Object.assign({}, g.prefs, {
    formats: r.text ? (r.formats || []).slice() : [],
    tableFormats: r.tables ? (r.tableFormats || []).slice() : [],
    offline: !!r.offline,
  });
  if (r.folder) $('#gFolder').value = r.folder + '\\' + baseOf(g.v.folder);
}

// The recipe the current ticks make.
function recipeNow() {
  const kinds = [...new Set([...g.items].map((i) => g.v.items[i].kind))].filter((k) => KIND_WORDS[k]);
  const p = grabPlan();
  const folder = parentOf($('#gFolder').value.trim());
  return {
    host: g.v.host, kinds, sameSite: g.same, hideSmall: g.hideSmall, text: p.text, formats: p.formats,
    tables: g.v.tables.length ? p.tables.length > 0 : !!(g.recipe && g.recipe.tables),
    tableFormats: g.prefs.tableFormats, offline: p.offline,
    folder: folder.toLowerCase() === parentOf(g.v.folder).toLowerCase() ? '' : folder,
  };
}

function recipeWords(r) {
  const bits = [];
  if (r.text && (r.formats || []).length) bits.push('Text as ' + r.formats.map((f) => FORMAT_WORDS[f]).join(', '));
  for (const k of r.kinds || []) bits.push(KIND_WORDS[k]);
  if (r.tables && (r.tableFormats || []).length) bits.push('Tables as ' + r.tableFormats.map((f) => FORMAT_WORDS[f]).join(', '));
  if (r.offline) bits.push('Offline copy');
  if (r.sameSite) bits.push('only from this site');
  if (r.folder) bits.push('into ' + r.folder);
  return bits.length ? bits.join(' · ') : 'Nothing ticked';
}

// ---------- Grabbed: search, watched pages, site choices ----------
let grabbedTab = 'search';

function fmtAgo(t) {
  const d = new Date(t);
  if (!t || isNaN(d) || d.getFullYear() < 2000) return '';
  const s = Math.max(0, (Date.now() - d.getTime()) / 1000);
  if (s < 60) return 'just now';
  if (s < 3600) return Math.round(s / 60) + ' min ago';
  if (s < 86400) return Math.round(s / 3600) + (Math.round(s / 3600) === 1 ? ' hour ago' : ' hours ago');
  return d.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' });
}
const EVERY = [[1, 'Every hour'], [6, 'Every 6 hours'], [24, 'Once a day'], [168, 'Once a week']];

async function refreshGrabbedBadge() {
  let n = 0;
  try { n = await api().WatchedUnseen(); } catch { return; }
  const b = $('#grabbedBadge');
  b.hidden = !n;
  b.textContent = String(n);
  $('#moreDot').hidden = !n;
  $('#btnGrabbed').title = n ? (n === 1 ? '1 watched page changed' : n + ' watched pages changed') : 'Search the pages you saved, and pages you watch for changes';
}

function openGrabbed(tab) {
  if (tab) grabbedTab = tab;
  const tabs = el('div', 'gtabs grtabs'); tabs.setAttribute('role', 'tablist');
  const body = el('div', 'grbody'); body.id = 'grBody';
  const draw = async () => {
    tabs.textContent = '';
    let unseen = 0; try { unseen = await api().WatchedUnseen(); } catch { /* */ }
    for (const [k, label] of [['search', 'Search'], ['watched', 'Watched pages' + (unseen ? ' (' + unseen + ' changed)' : '')], ['recipes', 'Site choices']]) {
      const b = el('button', 'chip' + (grabbedTab === k ? ' on' : ''), label); b.type = 'button';
      b.addEventListener('click', () => { grabbedTab = k; draw(); });
      b.setAttribute('role', 'tab'); b.setAttribute('aria-selected', grabbedTab === k); b.id = 'gr-' + k;
      tabs.append(b);
    }
    body.textContent = '';
    if (grabbedTab === 'search') drawSearch(body);
    else if (grabbedTab === 'watched') drawWatched(body, draw);
    else drawRecipes(body);
  };
  openDialog('Saved pages', [tabs, body], [['Close', 'primary']]);
  $('#dlg').classList.add('wide');
  draw();
}

function marked(text, marks) {
  const frag = document.createDocumentFragment();
  const r = Array.from(text);
  let at = 0;
  for (const [a, b] of marks || []) {
    if (a > at) frag.append(r.slice(at, a).join(''));
    frag.append(el('mark', '', r.slice(a, b).join('')));
    at = b;
  }
  frag.append(r.slice(at).join(''));
  return frag;
}

function drawSearch(body) {
  const q = el('input'); q.type = 'search'; q.id = 'gsQuery'; q.placeholder = 'Words to find in the pages you saved'; q.spellcheck = false;
  q.setAttribute('aria-label', 'Search');
  const out = el('div', 'grlist'); out.id = 'gsResults';
  let tm = 0;
  const run = async () => {
    const words = q.value.trim();
    const list = words ? await api().SearchGrabbed(words) : await api().GrabbedList();
    out.textContent = '';
    if (!list.length) {
      out.append(el('p', 'muted', words ? 'No saved page has all of these words.' : 'Nothing saved yet. Web pages you save show up here, and you can search their words.'));
      return;
    }
    out.append(el('div', 'muted grcount', words ? (list.length === 1 ? '1 page found' : list.length + ' pages found') : 'Every page you saved, newest first'));
    for (const h of list) {
      const row = el('div', 'grrow gsr');
      const t = el('div', 'grtitle', h.title || h.url);
      const sub = el('div', 'muted', [h.host, fmtAgo(h.when), h.pages > 1 ? h.pages + ' pages' : '', h.words ? h.words.toLocaleString() + ' words' : ''].filter(Boolean).join(' · '));
      row.append(t, sub);
      if (h.snippet) { const sn = el('div', 'grsnip'); sn.append(marked(h.snippet, h.marks)); row.append(sn); }
      const acts = el('div', 'gracts');
      acts.append(
        button('Open folder', 'small', () => api().OpenGrabFolder(h.folder).catch((e) => toast(String(e)))),
        button('Open page', 'small', () => api().OpenWebPage(h.url).catch((e) => toast(String(e)))),
        button('Forget', 'small', async () => { await api().ForgetGrabbed(h.id).catch(() => {}); run(); }),
      );
      row.append(acts);
      out.append(row);
    }
  };
  q.addEventListener('input', () => { clearTimeout(tm); tm = setTimeout(run, 200); });
  body.append(q, out);
  run();
  setTimeout(() => q.focus(), 0);
}

function changeLines(w) {
  const box = el('div', 'grdiff');
  if (!(w.new || []).length && !(w.gone || []).length) { box.append(el('p', 'muted', 'No change yet.')); return box; }
  for (const l of w.new || []) box.append(el('div', 'add', '+ ' + l));
  for (const l of w.gone || []) box.append(el('div', 'gone', '− ' + l));
  return box;
}

async function drawWatched(body, redraw) {
  const list = await api().WatchedPages();
  const out = el('div', 'grlist'); out.id = 'wpList';
  body.append(out);
  if (!list.length) {
    out.append(el('p', 'muted', 'No pages watched yet. Open More > Save a web page and click "Watch for changes": SwiftGet looks at it now and then and shows here what is new. Nothing pops up.'));
    return;
  }
  for (const w of list) {
    const row = el('div', 'grrow wprow' + (w.unseen ? ' unseen' : ''));
    row.dataset.id = w.id;
    const t = el('div', 'grtitle', w.title || w.url);
    if (w.unseen) t.prepend(el('span', 'dot', ''));
    const changed = w.changed && new Date(w.changed).getFullYear() > 2000;
    const state = w.error ? 'Could not look at it ' + fmtAgo(w.checked) + ': ' + w.error
      : (changed ? 'Changed ' + fmtAgo(w.changed) : 'No change since you added it') + ' · looked ' + fmtAgo(w.checked);
    const sub = el('div', 'muted wstate', w.host + ' · ' + state);
    const ev = el('select'); ev.setAttribute('aria-label', 'How often to look');
    for (const [h, label] of EVERY) { const o = el('option', '', label); o.value = h; if (h === w.every) o.selected = true; ev.append(o); }
    ev.addEventListener('change', () => api().SetWatchEvery(w.id, Number(ev.value)).catch((e) => toast(String(e))));
    const detail = el('div', 'wdetail'); detail.hidden = true;
    const acts = el('div', 'gracts');
    const what = button('What changed', 'small' + (w.unseen ? ' primary' : ''), async () => {
      detail.hidden = !detail.hidden;
      if (!detail.hidden) {
        detail.replaceChildren(changeLines(w));
        if (w.unseen) { await api().SeenWatched(w.id); w.unseen = false; row.classList.remove('unseen'); refreshGrabbedBadge(); }
      }
    });
    what.disabled = !changed;
    const now = button('Look now', 'small', async () => {
      now.disabled = true; now.textContent = 'Looking…';
      try { await api().CheckWatched(w.id); } catch (e) { toast(String(e)); }
      refreshGrabbedBadge();
      redraw();
    });
    acts.append(what, now, ev,
      button('Open page', 'small', () => api().OpenWebPage(w.url).catch((e) => toast(String(e)))),
      button('Stop watching', 'small', async () => { await api().StopWatching(w.id); refreshGrabbedBadge(); redraw(); }));
    row.append(t, sub, acts, detail);
    out.append(row);
  }
}

async function drawRecipes(body) {
  const list = await api().Recipes();
  const out = el('div', 'grlist'); out.id = 'rList';
  body.append(out);
  if (!list.length) {
    out.append(el('p', 'muted', 'No site choices yet. When you save a web page, tick "Remember these choices for this site": the next page you save from that site starts with the same ticks, formats and folder.'));
    return;
  }
  for (const r of list) {
    const row = el('div', 'grrow');
    row.append(el('div', 'grtitle', r.host), el('div', 'muted', recipeWords(r)));
    const acts = el('div', 'gracts');
    acts.append(button('Forget', 'small', async () => { await api().ForgetRecipe(r.host); row.remove(); }));
    row.append(acts);
    out.append(row);
  }
}

// ---------- Send to phone ----------
async function openPhone(id) {
  let s;
  try { s = await api().SendToPhone(id); } catch (e) { toast(String(e)); return; }
  const img = el('img', 'qr'); img.src = s.qr; img.alt = 'QR code for ' + s.name; img.id = 'phoneQR';
  const info = el('div', 'phoneinfo');
  info.append(
    el('div', 'pname', s.name),
    el('div', 'muted', fmtSize(s.size)),
    el('ol', 'psteps'),
  );
  const steps = info.querySelector('.psteps');
  for (const t of ['Connect the phone to the same Wi-Fi as this computer.', 'Open the phone\'s camera and point it at the code.', 'Tap the link that appears: the phone downloads the file.']) steps.append(el('li', '', t));
  const link = el('div', 'plink', s.url); link.id = 'phoneLink'; link.title = 'Or type this link in the phone\'s browser';
  info.append(el('div', 'muted small', 'Or type this in the phone\'s browser:'), link,
    el('div', 'muted small', 'The link works for ' + s.minutes + ' minutes, only on your home network. If Windows asks about SwiftGet and networks, allow Private networks.'));
  const box = el('div', 'phonebox'); box.append(img, info);
  openDialog('Send to phone', [box], [
    ['Stop sharing', '', () => { api().StopPhone(); toast('Phone links stopped'); }],
    ['Done', 'primary'],
  ]);
  $('#dlg').classList.add('wide');
}

// A live stream: record it from now until "Stop recording" (or N minutes).
function drawLiveBox(link, v) {
  $('#dlgTitle').textContent = 'Record a live stream';
  const nodes = [];
  const head = el('div', 'vhead');
  if (v.thumb) {
    const im = el('img', 'vthumb'); im.alt = ''; im.referrerPolicy = 'no-referrer'; im.src = v.thumb;
    im.addEventListener('error', () => im.remove());
    head.append(im);
  }
  const ht = el('div', 'vtitle');
  const tb = el('b', '', v.title); tb.id = 'vTitle';
  const badge = el('span', 'livebadge', 'LIVE NOW'); badge.id = 'vLive';
  ht.append(tb, el('span', 'muted', [v.uploader, v.site].filter(Boolean).join(' · ')), badge);
  head.append(ht);
  nodes.push(head, el('p', 'hint', 'SwiftGet records from now on, until you click "Stop recording" in your list. The recording becomes an MP4 video.'));

  const ql = el('label', '', 'Quality');
  const qbox = el('div', 'vq'); qbox.id = 'vQuality';
  let chosen = v.default;
  for (const c of v.choices.filter((x) => x.id !== 'mp3' && x.id !== 'm4a')) {
    const r = el('label', 'check vqrow');
    const inp = el('input'); inp.type = 'radio'; inp.name = 'vq'; inp.value = c.id; inp.id = 'vq-' + c.id; inp.checked = c.id === chosen;
    inp.addEventListener('change', () => { chosen = c.id; });
    r.append(inp, el('span', '', c.label));
    qbox.append(r);
  }
  if (qbox.children.length) nodes.push(ql, qbox);

  const ml = el('label', '', 'Stop by itself after (minutes)'); ml.htmlFor = 'vMinutes';
  const min = el('input'); min.type = 'number'; min.min = 1; min.max = 1440; min.id = 'vMinutes'; min.placeholder = 'empty = when you stop it';
  nodes.push(ml, min);
  const fl = el('label', '', 'Save in'); fl.htmlFor = 'vFolder';
  const folder = el('input'); folder.type = 'text'; folder.id = 'vFolder'; folder.spellcheck = false; folder.value = v.folder;
  const frow = el('div', 'row');
  frow.append(folder, button('Browse', '', async () => { const p = await api().ChooseFolder(folder.value); if (p) folder.value = p; }));
  nodes.push(fl, frow);

  $('#dlgBody').replaceChildren(...nodes);
  $('#dlgErr').hidden = true;
  const go = button('Start recording', 'primary', async () => {
    const m = min.value.trim() === '' ? 0 : Number(min.value);
    if (!(m >= 0 && m <= 1440 && Number.isInteger(m))) { dialogError('Write whole minutes from 1 to 1440, or leave it empty.'); return; }
    go.disabled = true;
    try {
      await api().AddVideo({ link, title: v.title, quality: chosen || 'best', subs: [], thumb: false, from: '', to: '', folder: folder.value,
        remember: false, playlist: false, entries: [], live: true, minutes: m });
      closeDialog();
      toast('Recording "' + v.title + '". Click Stop recording when you have enough.');
      filter = 'all'; setChip(); refreshSoon();
    } catch (e) { dialogError(String(e)); go.disabled = false; }
  });
  go.id = 'vRecord';
  $('#dlgBtns').replaceChildren(button('Cancel', '', closeDialog), go);
  setTimeout(() => go.focus(), 0);
}

// A whole list (api().Snapshot()): the rows the window knows are replaced.
function setSnap(s) {
  s = s || {};
  s.downloads = Array.isArray(s.downloads) ? s.downloads : [];
  s.history = Array.isArray(s.history) ? s.history : [];
  snap = s;
  // Shown now; "known" stays what the updates said (their changes are counted
  // from that), and the next update redraws the list from it.
  known.dirty = true;
}

// The "snapshot" event carries only the downloads that changed since the last
// one (bridge/updates.go). Returns whether anything in the list changed.
const known = { seq: -1, byId: new Map(), order: [] };
function takeUpdate(u) {
  if (!u || !Array.isArray(u.downloads)) return false;
  if (!u.full && u.seq !== known.seq + 1) {
    // One was missed (or the window just started): ask for everything, keep what is shown meanwhile.
    if (!known.asked) { known.asked = true; call(api().FullUpdate()); }
    snap = { ...u, downloads: snap.downloads, history: Array.isArray(u.history) ? u.history : [] };
    return false;
  }
  known.asked = false;
  if (u.full) known.byId = new Map();
  for (const v of u.downloads) known.byId.set(v.id, v);
  if (u.order) {
    known.order = u.order;
    if (!u.full) { const keep = new Set(u.order); for (const id of known.byId.keys()) if (!keep.has(id)) known.byId.delete(id); }
  }
  known.seq = u.seq;
  const changed = u.full || !!u.order || u.downloads.length > 0 || known.dirty;
  known.dirty = false;
  u.downloads = known.order.map((id) => known.byId.get(id)).filter(Boolean);
  u.history = Array.isArray(u.history) ? u.history : [];
  snap = u;
  return changed;
}

// quiet: nothing in the list changed, so its rows are left alone (they are
// redrawn at once by whatever changes the selection, the filter or a group).
function render(quiet) {
  renderTop();
  if (!quiet) renderQueue();
  renderDetail();
  watchParts();
}

// The "More" menu (Search, Download all game parts, Save a web page, Saved pages, Resume all).
function setupMore() {
  const m = $('#moreMenu'), b = $('#btnMore');
  const close = () => { m.hidden = true; b.setAttribute('aria-expanded', 'false'); };
  b.addEventListener('click', (e) => {
    e.stopPropagation();
    m.hidden = !m.hidden; b.setAttribute('aria-expanded', String(!m.hidden));
    if (!m.hidden) m.querySelector('.mi').focus();
  });
  m.addEventListener('click', (e) => { if (e.target.closest('.mi')) close(); });
  document.addEventListener('mousedown', (e) => { if (!m.hidden && !m.contains(e.target) && !b.contains(e.target)) close(); });
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && !m.hidden) { e.preventDefault(); close(); b.focus(); } });
}

// The one box at the top: a link downloads (or grabs the page), words search.
function omniChoices(t) {
  t = t.trim();
  if (!t) return [];
  const many = t.includes('\n') || /\s/.test(t) && t.split(/\s+/).every(looksLikeLink);
  if (looksLikeLink(t) || many) {
    const out = [['Download ' + (many ? 'these links' : 'this link'), 'add']];
    if (!many && /^https?:\/\//i.test(t) && !looksTorrent(t)) out.push(['Download all game parts', 'parts'], ['Save this page (text, pictures, files)', 'grab']);
    out.push(['Search for it', 'search']);
    return out;
  }
  return [['Search for "' + (t.length > 40 ? t.slice(0, 40) + '…' : t) + '"', 'search']];
}
function omniGo(t, how) {
  t = t.trim();
  if (!t) { openAdd(); return; }
  if (how === 'grab' || how === 'parts') { openGrabLink(t, true, how === 'parts'); return; }
  if (how === 'search') { openSearch(t); return; }
  const one = !t.includes('\n') && !/\s/.test(t);
  if (one && looksTorrent(t)) { openTorrent(t); return; }
  Promise.resolve(one && api().IsVideoLink(t)).catch(() => false)
    .then((isVid) => { if (isVid) openVideo(t); else openAdd(t.split(/\s+/).join('\n')); });
}
function setupOmni() {
  const inp = $('#omni'), menu = $('#omniMenu');
  let pickAt = 0, choices = [];
  const draw = () => {
    choices = omniChoices(inp.value);
    menu.textContent = '';
    menu.hidden = !choices.length || document.activeElement !== inp;
    pickAt = Math.min(pickAt, Math.max(0, choices.length - 1));
    choices.forEach(([label, how], i) => {
      const b = el('button', 'mi' + (i === pickAt ? ' on' : ''), label); b.type = 'button'; b.dataset.how = how;
      b.setAttribute('role', 'option'); b.setAttribute('aria-selected', i === pickAt);
      b.addEventListener('mousedown', (e) => { e.preventDefault(); go(how); });
      menu.append(b);
    });
  };
  const go = (how) => { const t = inp.value; inp.value = ''; menu.hidden = true; inp.blur(); omniGo(t, how); };
  inp.addEventListener('input', () => { pickAt = 0; draw(); });
  inp.addEventListener('focus', draw);
  inp.addEventListener('blur', () => { menu.hidden = true; });
  inp.addEventListener('keydown', (e) => {
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') { e.preventDefault(); pickAt = (pickAt + (e.key === 'ArrowDown' ? 1 : choices.length - 1)) % Math.max(1, choices.length); draw(); }
    if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); inp.value = ''; inp.blur(); }
  });
  $('#omniForm').addEventListener('submit', (e) => { e.preventDefault(); go(choices[pickAt] ? choices[pickAt][1] : 'add'); });
  document.addEventListener('keydown', (e) => {
    if ((e.ctrlKey || e.metaKey) && (e.key === 'l' || e.key === 'L') && !dlgOpen && !g) { e.preventDefault(); inp.focus(); inp.select(); }
  });
}

function looksLikeLink(t) { return /^(https?:\/\/|ftp:\/\/|magnet:\?)/i.test((t || '').trim()); }

function init() {
  $('#btnAdd').addEventListener('click', () => openAdd());
  $('#btnGrab').addEventListener('click', () => openGrabLink());
  $('#btnParts').addEventListener('click', () => openGrabLink('', false, true));
  $('#gShowParts').addEventListener('click', () => { if (g && !g.busy) openGrab(g.v, true); });
  $('#gWhole').addEventListener('click', () => { if (g && !g.busy) openGrab(g.v); });
  $('#gClose').addEventListener('click', closeGrab);
  $('#gFollow').addEventListener('click', openFollow);
  $('#gWatch').addEventListener('click', async () => {
    if (!g) return;
    try {
      await api().WatchPage(g.v.id, 24);
      $('#gWatch').textContent = 'Watched'; $('#gWatch').disabled = true;
      toast('SwiftGet will look at this page once a day. See what changed in Saved pages > Watched pages.');
    } catch (e) { toast(String(e)); }
  });
  $('#btnGrabbed').addEventListener('click', () => openGrabbed());
  $('#btnSearch').addEventListener('click', () => openSearch());
  refreshGrabbedBadge();
  setInterval(refreshGrabbedBadge, 30000);
  $('#gCancel').addEventListener('click', closeGrab);
  $('#gSave').addEventListener('click', doGrabSave);
  $('#gBrowse').addEventListener('click', async () => {
    const picked = await api().ChooseFolder($('#gFolder').value);
    if (picked) $('#gFolder').value = picked;
  });
  $('#btnPauseAll').addEventListener('click', () => api().PauseAll());
  $('#btnResumeAll').addEventListener('click', () => api().ResumeAll());
  $('#btnSettings').addEventListener('click', () => call(openSettings()));
  $('#btnSupport').addEventListener('click', openSupport);
  loadSupport();
  $('#btnWhenDone').addEventListener('click', openWhenDone);
  drawWhenDone();
  setupMore();
  setupOmni();
  $('#clipGo').addEventListener('click', () => call(takeClip()));
  $('#clipNo').addEventListener('click', hideClip);
  setupUpdates();
  showStartNote();
  document.querySelectorAll('.chip').forEach((c) => c.addEventListener('click', () => {
    filter = c.dataset.f; setChip(); renderQueue(); renderDetail();
  }));
  setChip();
  api().GetSettings().then((st) => { if (!st.welcomed) openWelcome(); }).catch(() => {});

  $('#selAll').addEventListener('click', pickAll);
  document.addEventListener('keydown', (e) => {
    const typing = /^(INPUT|TEXTAREA|SELECT)$/.test((document.activeElement || {}).tagName || '');
    if (!dlgOpen && !typing && (e.ctrlKey || e.metaKey) && (e.key === 'a' || e.key === 'A')) { e.preventDefault(); pickAll(); return; }
    if (!dlgOpen && e.key === 'Escape' && picked.size) { e.preventDefault(); clearPicks(); return; }
  });
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape' && dlgOpen) { e.preventDefault(); if (dlgEscape) dlgEscape(); else closeDialog(); return; }
    if (e.key === 'Escape' && g) { e.preventDefault(); closeGrab(); }
  });
  // Ctrl+V anywhere (outside a text box) opens "Add a download" with the link.
  document.addEventListener('paste', (e) => {
    if (dlgOpen || g || document.activeElement === $('#omni')) return;
    const t = e.clipboardData && e.clipboardData.getData('text');
    if (looksLikeLink(t)) {
      e.preventDefault();
      const one = t.trim();
      if (!one.includes('\n') && looksTorrent(one)) { openTorrent(one); return; }
      // A single video link goes straight to the video box.
      Promise.resolve(!one.includes('\n') && api().IsVideoLink(one)).catch(() => false)
        .then((isVid) => { if (isVid) openVideo(one); else openAdd(one); });
    }
  });
  // Dropping a link on the window adds it (and stops the window from opening the page).
  document.addEventListener('dragover', (e) => {
    e.preventDefault();
    const ours = e.dataTransfer && [...e.dataTransfer.types].includes(ROW_TYPE);
    if (!ours && !dlgOpen) $('#dropHint').hidden = false;
  });
  document.addEventListener('dragleave', (e) => { if (!e.relatedTarget) $('#dropHint').hidden = true; });
  setupListMenu();
  setupReorder();
  // Speed modes were taken out: one left on from before goes back to full speed.
  setTimeout(() => { if (snap.speedMode) call(api().SetSpeedMode('')); }, 1500);
  document.addEventListener('drop', (e) => {
    e.preventDefault();
    $('#dropHint').hidden = true;
    if (e.dataTransfer && [...e.dataTransfer.types].includes(ROW_TYPE)) return; // a row moved in the list
    const t = e.dataTransfer && (e.dataTransfer.getData('text/uri-list') || e.dataTransfer.getData('text'));
    if (looksLikeLink(t) && !dlgOpen) openAdd(t.split('\n').filter((l) => !l.startsWith('#')).join('\n').trim());
  });

  window.runtime.EventsOn('snapshot', (u) => { render(!takeUpdate(u)); selfTestCheck(); maybeAsk(); checkWhenDone(); });
  // Hidden or minimised: SwiftGet sends updates every 5 s instead of twice a second.
  // Said a moment later: a page that is closing also turns "hidden", and must
  // not slow down the updates of the window that stays.
  let seen;
  document.addEventListener('visibilitychange', () => {
    clearTimeout(seen);
    seen = setTimeout(() => call(api().Watching(!document.hidden)), 300);
  });
  window.runtime.EventsOn('clip', (link) => showClip(link));
  // The Chrome extension sent a page ("Save this page" / "Download all game parts"): show what is on it.
  window.runtime.EventsOn('grab', (id) => {
    api().GetGrab(id).then((v) => { if (dlgOpen) closeDialog(); openRead(v, v.mode === 'parts'); }, (e) => toast(String(e)));
  });
  // "More choices" under the SwiftGet button on a video in Chrome: the full video box.
  window.runtime.EventsOn('video', (link) => { if (dlgOpen) closeDialog(); openVideo(link, true); });
  window.runtime.EventsOn('torrent', (link) => { if (dlgOpen) closeDialog(); openTorrent(link); });
  window.runtime.EventsOn('whendone', (kind) => whenDoneFromAway(kind));
  // The Chrome extension handed over a download: show it.
  window.runtime.EventsOn('caught', (id) => {
    api().Snapshot().then((s) => {
      setSnap(s);
      if (filter !== 'all') { filter = 'all'; setChip(); }
      selected = id;
      render();
      const v = current();
      toast('From Chrome: ' + (v ? v.fileName : 'new download'));
      maybeAsk();
    });
  });
  refreshSoon();
  selfTestStart();
}

// Automatic check of the real window only (does nothing normally).
let selfTest = '';
async function selfTestStart() {
  try { selfTest = await api().SelfTestLink(); } catch { selfTest = ''; }
  if (selfTest) await api().Add(selfTest);
}
function selfTestCheck() {
  if (!selfTest) return;
  const done = document.querySelector('.qi .qs.done');
  if (done) {
    api().SelfTestReport('ok: ' + document.querySelector('.qi .qn').textContent + ' | ' + $('#dBanners').textContent);
    selfTest = '';
  }
}

function waitForBridge(tries) {
  if (window.go && window.go.bridge && window.runtime) { init(); return; }
  if (tries > 200) { document.body.textContent = 'SwiftGet could not start its window. Close it and open it again.'; return; }
  setTimeout(() => waitForBridge(tries + 1), 25);
}

// ---------- Search: YouTube, the Internet Archive and search plugins ----------
const CAT_WORDS = [['all', 'Anything'], ['movies', 'Films'], ['tv', 'TV shows'], ['music', 'Music'], ['games', 'Games'], ['software', 'Programs'], ['books', 'Books'], ['anime', 'Anime']];
// What the last search found stays, so closing the box (to download) loses nothing.
const srch = { words: '', cat: 'all', id: '', st: null, kind: 'all', sort: 'best', tab: 'results', timer: 0 };

function openSearch(words) {
  if (words) { srch.words = words; srch.tab = 'results'; }
  const tabs = el('div', 'gtabs grtabs'); tabs.setAttribute('role', 'tablist');
  const body = el('div', 'srbody');
  const draw = () => {
    tabs.textContent = '';
    for (const [k, label] of [['results', 'Search'], ['places', 'Places to search']]) {
      const b = el('button', 'chip' + (srch.tab === k ? ' on' : ''), label); b.type = 'button'; b.id = 'sr-' + k;
      b.setAttribute('role', 'tab'); b.setAttribute('aria-selected', srch.tab === k);
      b.addEventListener('click', () => { srch.tab = k; draw(); });
      tabs.append(b);
    }
    body.textContent = '';
    if (srch.tab === 'results') drawSearchBox(body); else drawPlaces(body);
  };
  openDialog('Search', [tabs, body], [['Close', 'primary']]);
  $('#dlg').classList.add('wide', 'search');
  draw();
}

function drawSearchBox(body) {
  const form = el('form', 'srform');
  const q = el('input'); q.type = 'search'; q.id = 'srQuery'; q.placeholder = 'What are you looking for?'; q.spellcheck = false; q.value = srch.words;
  q.setAttribute('aria-label', 'What to search for');
  const cat = el('select'); cat.id = 'srCat'; cat.setAttribute('aria-label', 'Kind');
  for (const [v, t] of CAT_WORDS) { const o = el('option', '', t); o.value = v; o.selected = v === srch.cat; cat.append(o); }
  const go = el('button', 'btn primary', 'Search'); go.type = 'submit'; go.id = 'srGo';
  form.append(q, cat, go);
  const bar = el('div', 'srbar'); bar.id = 'srBar';
  const out = el('div', 'grlist srlist'); out.id = 'srResults';
  const status = el('div', 'muted srstatus'); status.id = 'srStatus';
  form.addEventListener('submit', async (e) => {
    e.preventDefault();
    if (srch.id) call(api().StopSearch(srch.id));
    srch.words = q.value.trim(); srch.cat = cat.value; srch.st = null; srch.id = '';
    $('#dlgErr').hidden = true;
    try { srch.id = await api().StartSearch(srch.words, srch.cat); } catch (err) { dialogError(String(err)); return; }
    poll();
  });
  const poll = async () => {
    clearTimeout(srch.timer);
    if (!srch.id || !out.isConnected) return;
    try { srch.st = await api().SearchStatus(srch.id); } catch (err) { dialogError(String(err)); return; }
    drawResults(bar, out, status);
    if (!srch.st.done) srch.timer = setTimeout(poll, 500);
  };
  body.append(form, bar, status, out);
  drawResults(bar, out, status);
  if (srch.id && srch.st && !srch.st.done) poll();
  setTimeout(() => q.focus(), 0);
}

function srSorted(list) {
  const l = list.map((r, i) => [r, i]).filter(([r]) => srch.kind === 'all' || r.kind === srch.kind);
  const by = { seeds: ([a], [b]) => b.seeds - a.seeds, big: ([a], [b]) => b.size - a.size,
    small: ([a], [b]) => (a.size < 0 ? 1e18 : a.size) - (b.size < 0 ? 1e18 : b.size), new: ([a], [b]) => (b.when || '').localeCompare(a.when || '') }[srch.sort];
  return by ? l.sort(by) : l;
}

function drawResults(bar, out, status) {
  bar.textContent = ''; out.textContent = ''; status.textContent = '';
  const st = srch.st;
  if (!st) {
    out.append(el('p', 'muted', 'Type a few words and press Search. SwiftGet looks on YouTube, on the Internet Archive (free films, music, books and old programs) and in any search plugins you add under "Places to search".'));
    return;
  }
  const nv = st.results.filter((r) => r.kind === 'video').length;
  const nt = st.results.length - nv;
  for (const [k, label] of [['all', 'All ' + st.results.length], ['video', 'Videos ' + nv], ['torrent', 'Torrents ' + nt]]) {
    const b = el('button', 'chip' + (srch.kind === k ? ' on' : ''), label); b.type = 'button'; b.dataset.k = k;
    b.addEventListener('click', () => { srch.kind = k; drawResults(bar, out, status); });
    bar.append(b);
  }
  const sort = el('select'); sort.id = 'srSort'; sort.setAttribute('aria-label', 'Order');
  for (const [v, t] of [['best', 'Best match'], ['seeds', 'Most people sharing'], ['big', 'Biggest first'], ['small', 'Smallest first'], ['new', 'Newest first']]) {
    const o = el('option', '', t); o.value = v; o.selected = v === srch.sort; sort.append(o);
  }
  sort.addEventListener('change', () => { srch.sort = sort.value; drawResults(bar, out, status); });
  bar.append(sort);
  const bits = [];
  if (!st.done) bits.push('Still looking on ' + st.waiting.join(', ') + '…');
  for (const e of st.errors) bits.push(e.name + ': ' + e.error);
  status.textContent = bits.join('  ·  ');
  const list = srSorted(st.results);
  if (!list.length) {
    out.append(el('p', 'muted', st.done ? 'Nothing found. Try other words, or "Anything" as the kind.' : 'Looking…'));
    return;
  }
  for (const [r, i] of list) {
    const row = el('div', 'grrow srrow');
    row.dataset.kind = r.kind;
    if (r.thumb) {
      const im = el('img', 'srthumb'); im.alt = ''; im.loading = 'lazy'; im.referrerPolicy = 'no-referrer'; im.src = r.thumb;
      im.addEventListener('error', () => im.remove());
      row.append(im);
    }
    const mid = el('div', 'srmid');
    const t = el('div', 'grtitle', r.title);
    if (r.live) t.append(el('span', 'livebadge', 'LIVE'));
    const facts = [r.kind === 'video' ? 'Video' : 'Torrent', r.from + (r.also && r.also.length ? ' + ' + r.also.join(', ') : '')];
    if (r.size > 0) facts.push(fmtSize(r.size));
    if (r.duration > 0) facts.push(fmtDur(r.duration));
    if (r.seeds >= 0) facts.push(r.seeds + ' sharing');
    if (r.uploader) facts.push(r.uploader);
    if (r.when) facts.push(r.when);
    mid.append(t, el('div', 'muted', facts.join(' · ')));
    const acts = el('div', 'gracts');
    const dl = button('Download', 'small primary', () => srDownload(i, dl));
    acts.append(dl);
    if (r.page) acts.append(button('Open page', 'small', () => api().OpenWebPage(r.page).catch((e) => toast(String(e)))));
    mid.append(acts);
    row.append(mid);
    out.append(row);
  }
}

async function srDownload(i, btn) {
  btn.disabled = true; btn.textContent = 'Getting it…';
  let link;
  try { link = await api().SearchPick(srch.id, i); } catch (e) {
    btn.disabled = false; btn.textContent = 'Download'; dialogError(String(e)); return;
  }
  const r = srch.st.results[i];
  closeDialog();
  if (r.kind === 'video') openVideo(link, true); else openTorrent(link);
}

async function drawPlaces(body) {
  const info = await api().SearchPlaces();
  body.textContent = '';
  const list = el('div', 'grlist'); list.id = 'plList';
  for (const p of info.places) {
    const row = el('div', 'grrow plrow');
    const t = el('div', 'grtitle', p.name + (p.version ? ' ' + p.version : ''));
    row.append(t, el('div', 'muted', p.about));
    const acts = el('div', 'gracts');
    const lab = el('label', 'check');
    lab.append(check(p.on, async (on) => { await call(api().SetPlaceOn(p.id, on)); }, 'Search on ' + p.name), el('span', '', 'Search here'));
    acts.append(lab);
    if (p.plugin) acts.append(button('Remove', 'small', async () => { await call(api().RemoveSearchPlugin(p.id)); drawPlaces(body); }));
    row.append(acts);
    list.append(row);
  }
  const add = el('div', 'pladd');
  add.append(el('h4', '', 'Add a search plugin'));
  add.append(el('p', 'hint', 'SwiftGet uses the same search plugins as qBittorrent (files ending in .py). Paste the link of the raw .py file, or pick one on this computer. A plugin is a small program, so only add plugins from people you trust.'));
  if (!info.python) add.append(banner('warn', 'Plugins need Python, which is not on this computer. Get it free from python.org (tick "Add python.exe to PATH" when installing), then open SwiftGet again.'));
  const row = el('div', 'row');
  const link = el('input'); link.type = 'text'; link.id = 'plLink'; link.placeholder = 'https://…/plugin.py'; link.spellcheck = false;
  const addBtn = button('Add', '', async () => {
    addBtn.disabled = true; $('#dlgErr').hidden = true;
    try { const p = await api().AddSearchPlugin(link.value); toast('Added "' + p.name + '".'); drawPlaces(body); } catch (e) { dialogError(String(e)); addBtn.disabled = false; }
  });
  addBtn.id = 'plAdd';
  row.append(link, addBtn, button('Pick a file', '', async () => {
    try { const p = await api().PickSearchPlugin(); if (p && p.name) { toast('Added "' + p.name + '".'); drawPlaces(body); } } catch (e) { dialogError(String(e)); }
  }));
  add.append(row);
  body.append(list, add);
}

// ---------- right-click menu on a download or a group ----------
function rowKey(r) { return r.dataset.id || (r.dataset.set != null ? 'g:' + r.dataset.set : ''); }
function idsOfKey(key) {
  if (key.startsWith('g:')) { const n = key.slice(2); return snap.downloads.filter((v) => v.set === n).map((v) => v.id); }
  return [key];
}

function closeMenu() { const m = $('#ctxMenu'); if (!m.hidden) { m.hidden = true; m.textContent = ''; } }

function showMenu(x, y, items) {
  const m = $('#ctxMenu');
  m.textContent = '';
  for (const it of items) {
    if (it === '-') { m.append(el('div', 'msep')); continue; }
    const b = el('button', 'mi' + (it.danger ? ' danger' : ''), it.label); b.type = 'button'; b.setAttribute('role', 'menuitem');
    b.addEventListener('click', () => { closeMenu(); it.fn(); });
    m.append(b);
  }
  m.hidden = false;
  const r = m.getBoundingClientRect();
  m.style.left = Math.max(4, Math.min(x, innerWidth - r.width - 4)) + 'px';
  m.style.top = Math.max(4, Math.min(y, innerHeight - r.height - 4)) + 'px';
  const first = m.querySelector('.mi'); if (first) first.focus();
}

function menuFor(key) {
  if (key.startsWith('g:')) {
    const name = key.slice(2);
    const list = snap.downloads.filter((v) => v.set === name);
    const items = [];
    if (list.some((v) => ['running', 'waiting', 'link'].includes(v.status))) items.push({ label: 'Pause all', fn: () => call(api().PauseGroup(name)) });
    if (list.some((v) => v.status === 'paused' || v.status === 'error')) items.push({ label: 'Resume all', fn: () => call(api().ResumeGroup(name)) });
    items.push({ label: isOpen(name) ? 'Hide the files' : 'Show the files', fn: () => { toggleGroup(name); actionsKey = ''; renderQueue(); renderDetail(); } },
      { label: 'Open folder', fn: () => call(api().OpenGroupFolder(name)) },
      { label: 'Rename…', fn: () => openRenameGroup(name) },
      { label: 'Ungroup', fn: () => call(api().SetGroup(list.map((v) => v.id), '')).then(refreshSoon) },
      '-',
      { label: 'Remove group…', danger: true, fn: () => { select(key); $('#dActions').querySelector('.danger').click(); } });
    return items;
  }
  const v = snap.downloads.find((x) => x.id === key);
  if (!v) return [];
  const id = v.id;
  const items = [];
  if (v.status === 'done') {
    if (v.scan !== 'threat') items.push({ label: v.torrent && v.torrent.all > 1 ? 'Open folder' : 'Open file', fn: () => doOpen(id) });
    items.push({ label: 'Show in folder', fn: () => call(api().OpenFolder(id)) });
    if (v.unpacked && v.unpacked !== '-') items.push({ label: 'Open unpacked folder', fn: () => call(api().OpenUnpacked(id)) });
  }
  if (v.status === 'running' && !v.live) items.push({ label: 'Pause', fn: () => doPause(id) });
  if (v.status === 'waiting' || v.status === 'link') items.push({ label: 'Pause', fn: () => call(api().Pause(id)) });
  if (v.status === 'paused' || v.status === 'error') items.push({ label: 'Resume', fn: () => call(api().Resume(id)) });
  if (canRefresh(v)) items.push({ label: 'Refresh link…', fn: () => openChangeLink(id) });
  if (v.status !== 'done') items.push({ label: (v.openWhenDone ? '✓ ' : '') + 'Open when done', fn: () => { call(api().SetOpenWhenDone(id, !v.openWhenDone)).then(refreshSoon); toast(v.openWhenDone ? 'It will not open by itself.' : '"' + v.fileName + '" opens by itself when it is done.'); } });
  if (['waiting', 'paused', 'error', 'link'].includes(v.status)) items.push({ label: 'Download next', fn: () => { call(api().DownloadNext(id)); toast('"' + v.fileName + '" starts next.'); } });
  if (v.status === 'done' || v.status === 'error') {
    if (v.video) items.push({ label: 'Download again…', fn: () => openVideo(v.url, true) });
    else if (!v.torrent) items.push({ label: 'Download again', fn: async () => { const r = await api().Add(v.url); if (r.errors && r.errors.length) toast(r.errors[0]); else { toast('Downloading "' + v.fileName + '" again.'); refreshSoon(); } } });
  }
  items.push('-');
  items.push({ label: v.torrent ? 'Copy magnet link' : 'Copy link', fn: () => call(api().CopyText(v.url)).then(() => toast('Link copied.')) });
  const page = v.page || (v.video ? v.url : '');
  if (page) items.push({ label: 'Open the web page', fn: () => call(api().OpenWebPage(page)) });
  items.push({ label: 'Move to a group…', fn: () => openMoveToGroup([id]) });
  if (v.set) items.push({ label: 'Take out of "' + (v.set.length > 24 ? v.set.slice(0, 22) + '…' : v.set) + '"', fn: () => call(api().SetGroup([id], '')).then(refreshSoon) });
  items.push('-', { label: 'Remove…', danger: true, fn: () => doRemove(id) });
  return items;
}

function menuForPicked() {
  const ids = pickedIds();
  const list = snap.downloads.filter((v) => ids.includes(v.id));
  const items = [];
  if (list.some((v) => ['running', 'waiting', 'link'].includes(v.status))) items.push({ label: 'Pause ' + list.length, fn: async () => { for (const id of ids) await api().Pause(id); refreshSoon(); } });
  if (list.some((v) => v.status === 'paused' || v.status === 'error')) items.push({ label: 'Resume ' + list.length, fn: async () => { for (const id of ids) await api().Resume(id); refreshSoon(); } });
  items.push({ label: 'Move to a group…', fn: () => openMoveToGroup(ids) },
    { label: 'Copy links', fn: () => call(api().CopyText(list.map((v) => v.url).join('\n'))).then(() => toast(list.length + ' links copied.')) },
    '-', { label: 'Remove ' + list.length + '…', danger: true, fn: () => removeMany(list) });
  return items;
}

function openMoveToGroup(ids) {
  const inp = el('input'); inp.type = 'text'; inp.id = 'moveGroup'; inp.spellcheck = false; inp.setAttribute('list', 'groupNames');
  inp.placeholder = 'A new or existing group';
  const dl = el('datalist'); dl.id = 'groupNames';
  for (const n of new Set(snap.downloads.map((v) => v.set).filter(Boolean))) { const o = el('option'); o.value = n; dl.append(o); }
  const lab = el('label', '', 'Group name'); lab.htmlFor = 'moveGroup';
  openDialog('Move to a group', [lab, inp, dl, el('div', 'hint', 'Downloads in one group show as one row with one progress bar.')], [['Cancel', ''], ['Move', 'primary', async () => {
    const n = inp.value.trim();
    if (!n) { dialogError('Write a group name.'); return true; }
    await call(api().SetGroup(ids, n));
    refreshSoon();
  }]]);
  setTimeout(() => inp.focus(), 0);
}

function setupListMenu() {
  const list = $('#qlist');
  list.addEventListener('contextmenu', (e) => {
    const r = e.target.closest('.qi');
    if (!r) return;
    e.preventDefault();
    const key = rowKey(r);
    if (picked.size >= 2 && picked.has(key)) { showMenu(e.clientX, e.clientY, menuForPicked()); return; }
    if (picked.size) clearPicks(false);
    if (selected !== key) select(key);
    showMenu(e.clientX, e.clientY, menuFor(key));
  });
  list.addEventListener('keydown', (e) => {
    const r = e.target.closest('.qi');
    if (!r || !(e.key === 'ContextMenu' || (e.shiftKey && e.key === 'F10'))) return;
    e.preventDefault();
    const b = r.getBoundingClientRect();
    showMenu(b.left + 40, b.bottom, menuFor(rowKey(r)));
  });
  document.addEventListener('mousedown', (e) => { if (!e.target.closest('#ctxMenu')) closeMenu(); });
  // Right-click in any text box: Cut / Copy / Paste / Select all (Windows'
  // own menu is off inside the window). Selected text elsewhere: Copy.
  document.addEventListener('contextmenu', (e) => {
    if (e.defaultPrevented) return;
    const box = e.target.closest('input, textarea');
    const typed = box && !box.disabled && (box.tagName === 'TEXTAREA' || ['text', 'search', 'url', 'number', 'password', ''].includes(box.type));
    const picked = String(getSelection() || '');
    if (!typed && !picked) return;
    e.preventDefault();
    if (!typed) { showMenu(e.clientX, e.clientY, [{ label: 'Copy', fn: () => call(api().CopyText(picked)) }]); return; }
    box.focus();
    let s = 0, en = 0;
    try { s = box.selectionStart ?? 0; en = box.selectionEnd ?? 0; } catch { /* number boxes have no selection */ }
    const sel = box.value.slice(s, en);
    const put = (t) => {
      box.focus();
      try { box.setRangeText(t, s, en, 'end'); } catch { box.value = t; }
      box.dispatchEvent(new Event('input', { bubbles: true }));
    };
    const items = [];
    if (!box.readOnly && sel && box.type !== 'password') items.push({ label: 'Cut', fn: () => { call(api().CopyText(sel)); put(''); } });
    if (sel && box.type !== 'password') items.push({ label: 'Copy', fn: () => call(api().CopyText(sel)) });
    if (!box.readOnly) items.push({ label: 'Paste', fn: async () => { const t = await api().PasteText(); if (t) put(box.tagName === 'TEXTAREA' ? t : t.replace(/\r?\n/g, ' ').trim()); } });
    items.push({ label: 'Select all', fn: () => { box.focus(); box.select(); } });
    showMenu(e.clientX, e.clientY, items);
  });
  document.addEventListener('keydown', (e) => {
    const m = $('#ctxMenu');
    if (m.hidden) return;
    if (e.key === 'Escape') { e.preventDefault(); e.stopImmediatePropagation(); closeMenu(); return; }
    if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const all = [...m.querySelectorAll('.mi')];
      const i = all.indexOf(document.activeElement);
      all[(i + (e.key === 'ArrowDown' ? 1 : all.length - 1)) % all.length].focus();
    }
  }, true);
  window.addEventListener('blur', closeMenu);
  window.addEventListener('resize', closeMenu);
}

// ---------- drag a row to change the order (lower starts sooner) ----------
const ROW_TYPE = 'application/x-swiftget-row';
function setupReorder() {
  const list = $('#qlist');
  list.addEventListener('dragstart', (e) => {
    const r = e.target.closest && e.target.closest('.qi');
    if (!r) return;
    dragKey = rowKey(r);
    e.dataTransfer.setData(ROW_TYPE, dragKey);
    e.dataTransfer.effectAllowed = 'move';
    r.classList.add('dragging');
  });
  list.addEventListener('dragend', () => { dragKey = ''; renderQueue(); for (const r of list.querySelectorAll('.dragging, .dropabove')) r.classList.remove('dragging', 'dropabove'); });
  list.addEventListener('dragover', (e) => {
    if (!dragKey) return;
    e.preventDefault();
    for (const x of list.querySelectorAll('.dropabove')) x.classList.remove('dropabove');
    const r = e.target.closest('.qi');
    if (r && rowKey(r) !== dragKey) r.classList.add('dropabove');
  });
  list.addEventListener('drop', (e) => {
    if (!dragKey) return;
    e.preventDefault();
    e.stopPropagation();
    const r = e.target.closest('.qi');
    const ids = idsOfKey(dragKey);
    let before = '';
    if (r) {
      const k = rowKey(r);
      if (k === dragKey) return;
      before = idsOfKey(k)[0] || '';
      // Dropped on a file inside another group: go above that whole group.
      const v = snap.downloads.find((x) => x.id === before);
      const g = v && v.set && groupsOf(snap.downloads).get(v.set);
      if (g && dragKey !== 'g:' + v.set && !ids.includes(before)) before = g[0].id;
    }
    for (const x of list.querySelectorAll('.dropabove, .dragging')) x.classList.remove('dropabove', 'dragging');
    dragKey = '';
    call(api().Move(ids, before)).then(refreshSoon);
  });
}

// ---------- New episodes: follow news feeds (RSS) ----------
async function openFeeds() {
  const link = el('input'); link.type = 'url'; link.id = 'fdLink'; link.placeholder = 'Link of a feed (RSS), like a show\'s torrent feed or a YouTube channel feed'; link.spellcheck = false;
  link.setAttribute('aria-label', 'Feed link');
  const words = el('input'); words.type = 'text'; words.id = 'fdWords'; words.placeholder = 'Only titles with these words, like 1080p (optional)'; words.spellcheck = false;
  words.setAttribute('aria-label', 'Words the title must have');
  const addB = button('Follow', 'primary', async () => {
    if (!link.value.trim()) { dialogError('Paste the feed\'s link first.'); return; }
    addB.disabled = true; addB.textContent = 'Reading…';
    try { await api().AddFeed(link.value.trim(), words.value.trim(), ''); link.value = ''; words.value = ''; $('#dlgErr').hidden = true; await draw(); } catch (e) { dialogError(String(e)); }
    addB.disabled = false; addB.textContent = 'Follow';
  });
  addB.id = 'fdAdd';
  const addRow = el('div', 'row fdadd'); addRow.append(link, words, addB);
  const hint = el('div', 'hint', 'SwiftGet looks at each feed every so often and downloads new items whose title has all your words (put a minus before a word to skip titles with it, like -720p). What is in the feed now is not downloaded; use Show items to get one by hand. Torrents get every file; videos use your remembered quality.');
  const list = el('div', 'grlist'); list.id = 'fdList';
  const EVERY = [[15, 'every 15 minutes'], [30, 'every 30 minutes'], [60, 'every hour'], [180, 'every 3 hours'], [360, 'every 6 hours'], [1440, 'once a day']];
  async function draw() {
    const fs = (await api().Feeds()) || [];
    list.textContent = '';
    if (!fs.length) { list.append(el('p', 'muted', 'You follow no feeds yet.')); return; }
    for (const f of fs) {
      const r = el('div', 'grrow fdrow'); r.dataset.id = f.id;
      r.append(el('div', 'grtitle', f.name));
      r.append(el('div', 'muted', [f.url, f.got ? f.got + ' downloaded' : 'nothing new yet', f.last ? 'looked ' + fmtTime(f.last) : ''].filter(Boolean).join(' · ')));
      if (f.error) r.append(el('div', 'ext bad', f.error));
      const opts = el('div', 'row fdopts');
      const w = el('input'); w.type = 'text'; w.value = f.words || ''; w.placeholder = 'words (empty = everything new)'; w.className = 'fdw'; w.setAttribute('aria-label', 'Words for ' + f.name);
      const ev = el('select'); ev.className = 'fde'; ev.setAttribute('aria-label', 'How often');
      for (const [v, t] of EVERY) { const o = el('option', '', t); o.value = v; if (f.every === v) o.selected = true; ev.append(o); }
      const on = el('input'); on.type = 'checkbox'; on.checked = !!f.on; on.className = 'fdon';
      const onL = el('label', 'check'); onL.append(on, document.createTextNode('On'));
      const save = () => call(api().SetFeed(f.id, w.value, f.folder || '', Number(ev.value), on.checked));
      w.addEventListener('change', save); ev.addEventListener('change', save); on.addEventListener('change', save);
      opts.append(w, ev, onL);
      r.append(opts);
      const items = el('div', 'fditems'); items.hidden = true;
      const acts = el('div', 'gracts');
      const look = button('Look now', 'small', async () => {
        look.disabled = true;
        try { const n = await api().LookFeed(f.id); toast(n ? 'Downloading ' + n + ' new from ' + f.name + '.' : 'Nothing new in ' + f.name + '.'); refreshSoon(); } catch (e) { toast(String(e)); }
        look.disabled = false; draw();
      });
      look.className += ' fdlook';
      const show = button('Show items', 'small', async () => {
        if (!items.hidden) { items.hidden = true; return; }
        items.hidden = false; items.textContent = 'Reading…';
        let its = [];
        try { its = (await api().FeedItems(f.id)) || []; } catch (e) { items.textContent = String(e); return; }
        items.textContent = '';
        for (const it of its.slice(0, 40)) {
          const ir = el('div', 'fditem' + (it.match ? ' match' : ''));
          ir.append(el('span', 'fdt', it.title || it.link), el('span', 'muted', it.kind === 'torrent' ? 'torrent' : it.kind === 'video' ? 'video' : 'file'));
          ir.append(button('Download', 'small', async () => {
            try { await api().GetFeedItem(f.id, it.link, it.title); toast('Downloading "' + (it.title || 'it') + '".'); refreshSoon(); } catch (e) { toast(String(e)); }
          }));
          items.append(ir);
        }
        if (!its.length) items.append(el('p', 'muted', 'The feed is empty.'));
      });
      show.className += ' fdshow';
      const rm = button('Stop following', 'small', async () => { await call(api().RemoveFeed(f.id)); draw(); });
      rm.className += ' fdrm';
      acts.append(look, show, rm);
      r.append(acts, items);
      list.append(r);
    }
  }
  openDialog('New episodes', [addRow, hint, list], [['Close', 'primary']]);
  $('#dlg').classList.add('wide');
  await draw();
}

// ---------- Phone remote (left list) ----------
async function openRemote() {
  const body = el('div', 'rmdlg');
  const draw = async (start) => {
    body.textContent = '';
    let on = false; try { on = await api().RemoteOn(); } catch { /* older build */ }
    const steps = el('ol', 'wlist');
    for (const t of ['Connect the phone to the same Wi-Fi as this computer (the same router). Not mobile data.',
      'Open the phone\'s camera and point it at the code below, then tap the link that appears.',
      'The SwiftGet page opens on the phone: see the speed, pause, resume or remove downloads, save finished files on the phone, add links (videos and torrents too) or search.',
      'Tip: in the phone\'s browser, choose "Add to Home screen". The link stays the same, even after SwiftGet restarts.']) steps.append(el('li', '', t));
    body.append(steps);
    if (!on && !start) {
      const b = button('Switch on the phone remote', 'primary', () => draw(true)); b.id = 'rmOn';
      body.append(b);
      return;
    }
    let info;
    try { info = await api().StartRemote(); } catch (e) { body.append(el('div', 'ext bad', String(e))); return; }
    const box = el('div', 'remotebox');
    const img = el('img'); img.src = info.qr; img.alt = 'QR code of the remote link'; img.className = 'qr'; img.id = 'rmQR';
    const t = el('div', 'rmtext');
    t.append(el('div', 'muted', 'Or type this into the phone\'s browser:'));
    const l = el('div', 'rmlink big', info.url); l.id = 'rmLink';
    const off = button('Stop the remote', 'small', async () => { await call(api().StopRemote()); draw(false); }); off.id = 'rmOff';
    t.append(l, off);
    box.append(img, t);
    body.append(box);
    const help = el('details', 'rmhelp');
    help.append(el('summary', '', 'The phone cannot open it?'));
    const hl = el('ul', 'wlist');
    for (const x of ['The phone must use the same router as this computer. Switch off mobile data and any VPN app on the phone.',
      'A "guest" Wi-Fi keeps phones away from computers: use the main Wi-Fi.',
      'A VPN on this computer can also block it: switch it off while you use the remote.',
      'If Windows asked whether SwiftGet may use the network, it needs "Allow".',
      'Type the link exactly, starting with http:// (not https://).']) hl.append(el('li', '', x));
    help.append(hl);
    body.append(help);
  };
  openDialog('Phone remote', [body], [['Close', 'primary']]);
  $('#dlg').classList.add('welcome');
  await draw(false);
}

// ---------- History: everything ever downloaded ----------
function openHistory() {
  const q = el('input'); q.type = 'search'; q.id = 'hQuery'; q.placeholder = 'Find something you downloaded before'; q.spellcheck = false;
  q.setAttribute('aria-label', 'Search the history');
  const out = el('div', 'grlist'); out.id = 'hList';
  let tm = 0;
  const run = async () => {
    const list = (await api().History(q.value.trim())) || [];
    out.textContent = '';
    if (!list.length) { out.append(el('p', 'muted', q.value.trim() ? 'Nothing you downloaded has all of these words.' : 'Finished downloads show up here, even after you remove them from the list.')); return; }
    for (const h of list) {
      const row = el('div', 'grrow hrow');
      row.append(el('div', 'grtitle', h.name));
      const kindWord = { video: 'Video', torrent: 'Torrent', file: 'File' }[h.kind] || 'File';
      row.append(el('div', 'muted', [kindWord, h.size > 0 ? fmtSize(h.size) : '', fmtTime(h.finished), h.group ? 'in "' + h.group + '"' : '', h.exists ? '' : 'file no longer there'].filter(Boolean).join(' · ')));
      const acts = el('div', 'gracts');
      acts.append(button('Download again', 'small primary', async () => {
        closeDialog();
        if (h.kind === 'video') { openVideo(h.link, true); return; }
        if (h.kind === 'torrent') { openTorrent(h.link); return; }
        const r = await api().Add(h.link);
        if (r.errors && r.errors.length) toast(r.errors[0]); else { toast('Downloading "' + h.name + '" again.'); refreshSoon(); }
      }));
      if (h.exists) acts.append(button('Show in folder', 'small', () => call(api().ShowFile(h.savedAs))));
      acts.append(button('Copy link', 'small', () => call(api().CopyText(h.link)).then(() => toast('Link copied.'))));
      row.append(acts);
      out.append(row);
    }
  };
  q.addEventListener('input', () => { clearTimeout(tm); tm = setTimeout(run, 200); });
  openDialog('History', [q, out], [['Clear history', '', () => {
    ask('Clear the history?', 'SwiftGet forgets the list of finished downloads. The files stay where they are.', [['Cancel', ''], ['Clear', 'danger', () => call(api().ClearHistory()).then(() => toast('History cleared.'))]]);
    return true;
  }], ['Close', 'primary']]);
  $('#dlg').classList.add('wide');
  run();
}

// ---------- Adding SwiftGet to Chrome (welcome guide, Settings > Chrome) ----------
// Three steps with a small drawing of Chrome's page, and a line that says when
// Chrome is connected (it looks every second while it is on the screen).
function chromeSteps() {
  const box = el('div', 'csteps');
  const line = el('div', 'ext'); line.id = 'extLive'; line.setAttribute('role', 'status');
  const pic = el('div', 'cpic'); pic.setAttribute('aria-hidden', 'true');
  const n = (x) => el('i', 'cnum', x);
  const bar = el('div', 'cbar'); bar.append(n('1'), el('span', 'curl', 'chrome://extensions'));
  const top = el('div', 'ctop'); const dev = el('span', 'cdev', 'Developer mode'); dev.append(el('span', 'csw')); dev.prepend(n('2'));
  top.append(el('span', 'ctitle', 'Extensions'), dev);
  const low = el('div', 'clow'); const load = el('span', 'cload'); load.append(n('3'), el('span', 'cbtn', 'Load unpacked'));
  low.append(load, el('span', 'cbtn dim', 'Pack extension'), el('span', 'cbtn dim', 'Update'));
  pic.append(bar, top, low);
  const ol = el('ol', 'cslist');
  const li = (parts, btn) => {
    const x = el('li'); const t = el('div', 'cstext');
    for (const p of parts) t.append(typeof p === 'string' ? document.createTextNode(p) : p);
    x.append(t); if (btn) x.append(btn); ol.append(x);
  };
  const b = (t) => el('b', '', t);
  const b1 = button('Copy the address and open Chrome', 'small primary', () => call(api().OpenChromeExtensions()).then(() => toast('Copied. In Chrome, press Ctrl+V and then Enter.')));
  b1.id = 'wCopyExt';
  li(['Press this button. In the Chrome window that opens, press ', b('Ctrl+V'), ', then ', b('Enter'), '.'], b1);
  li(['Switch on ', b('Developer mode'), ', at the top right, and leave it on.']);
  const b3 = button('Copy the folder\'s address', 'small', async () => {
    const e = await api().ExtensionInfo();
    if (!e.folder) { toast('The extension folder is missing. Run SwiftGet-Setup.exe again.'); return; }
    call(api().CopyText(e.folder)).then(() => toast('Copied. In the "Folder" box, press Ctrl+V.'));
  });
  b3.id = 'wCopyFolder';
  li(['Press this button, then click ', b('Load unpacked'), ' in Chrome. In the ', b('Folder'), ' box at the bottom, press ', b('Ctrl+V'), ' and click ', b('Select Folder'), '.'], b3);
  const where = el('div', 'hint cwhere');
  const openBtn = button('Show the folder', 'small', () => call(api().OpenExtensionFolder()));
  openBtn.id = 'wOpenExt';
  box.append(line, pic, ol, where);
  const look = async () => {
    let e; try { e = await api().ExtensionInfo(); } catch { return; }
    where.replaceChildren(document.createTextNode(e.folder ? 'The folder: ' + e.folder + ' ' : 'The extension folder is missing. Run SwiftGet-Setup.exe again. '));
    if (e.folder) where.append(openBtn);
    const done = e.connected && !e.old;
    box.classList.toggle('done', done);
    line.className = 'ext ' + (done ? 'ok' : e.old || !e.ready ? 'bad' : '');
    line.textContent = !e.ready ? 'Not ready: ' + (e.error || 'SwiftGet could not open its door for the extension.')
      : done ? 'Connected. SwiftGet is in Chrome (extension ' + e.version + ').'
        : e.old ? 'Chrome still uses an older SwiftGet extension (' + e.version + '; the newest is ' + e.newest + '). Open chrome://extensions and press the round Reload arrow on SwiftGet. If that does not help, press Remove there and do the steps below again.'
          : 'Not connected yet. This line changes by itself when it works.';
  };
  look();
  const t = setInterval(() => { if (box.isConnected) look(); else clearInterval(t); }, 1000);
  return box;
}

// A newer SwiftGet: looked for once a day (Settings > General), shown as a
// quiet bar. Nothing is installed before "Update now".
async function lookForUpdate() {
  let s; try { s = await api().GetSettings(); } catch { return; }
  if (s.noUpdateCheck || !$('#updBar').hidden) return;
  if (Date.now() - Number(localStorage.getItem('updLooked') || 0) < 20 * 3600 * 1000) return;
  let u; try { u = await api().CheckUpdate(); } catch { return; } // no internet: next time
  localStorage.setItem('updLooked', String(Date.now()));
  if (!u.on || !u.newer || localStorage.getItem('updLater') === u.latest) return;
  $('#updText').textContent = 'SwiftGet ' + u.latest + ' is out.' + (u.notes ? ' ' + u.notes : '');
  $('#updBar').dataset.version = u.latest;
  $('#updBar').hidden = false;
}
// After a crash (SwiftGet started again by itself) or a damaged saved file: a
// quiet bar, once.
function showStartNote() {
  api().StartNote().then((n) => {
    if (!n || !n.text) return;
    $('#startText').textContent = n.text;
    $('#startReport').hidden = !n.report;
    $('#startBar').hidden = false;
  }).catch(() => {});
  $('#startNo').addEventListener('click', () => { $('#startBar').hidden = true; });
  $('#startReport').addEventListener('click', () => call(api().ShowCrashReport()));
}

function setupUpdates() {
  $('#updNo').addEventListener('click', () => { localStorage.setItem('updLater', $('#updBar').dataset.version); $('#updBar').hidden = true; });
  $('#updGo').addEventListener('click', async () => {
    const b = $('#updGo'); b.disabled = true; b.textContent = 'Downloading the update…';
    try { await api().InstallUpdate(); b.textContent = 'Closing to update…'; } catch (e) { b.disabled = false; b.textContent = 'Update now'; toast(String(e)); }
  });
  setTimeout(lookForUpdate, 15000);
  setInterval(lookForUpdate, 3600 * 1000);
}

// ---------- Welcome guide (first start; Settings > General shows it again) ----------
async function openWelcome() {
  let s = {}; try { s = await api().GetSettings(); } catch { /* ignore */ }
  const step = (title, nodes) => { const sec = el('section', 'wstep'); sec.append(el('h3', '', title), ...nodes); return sec; };
  const dirLine = el('div', 'wdir', s.downloadDir || '');
  dirLine.id = 'wDir';
  const chg = button('Choose another folder', 'small', async () => {
    const p = await api().ChooseFolder(s.downloadDir);
    if (!p) return;
    try { s = await api().SaveSettings({ ...(await api().GetSettings()), downloadDir: p }); dirLine.textContent = p; } catch (e) { dialogError(String(e)); }
  });
  chg.id = 'wChangeDir';
  const s1 = step('Welcome to SwiftGet', [
    el('p', '', 'SwiftGet downloads files fast, with many connections at once, and picks up where it stopped if the internet drops.'),
    el('p', '', 'Your downloads are saved here, sorted into Videos, Music, Pictures, Documents, Programs and more:'),
    dirLine, chg,
  ]);
  const s2 = step('Add SwiftGet to Chrome', [
    el('p', '', 'This is optional, but it is the easiest way to use SwiftGet: Chrome hands it every download by itself, and videos get a Download button.'),
    chromeSteps(),
  ]);
  s2.append(el('p', 'muted', 'Next, a short tour shows where everything is. Closing the window keeps downloads running: SwiftGet stays next to the clock.'));
  const steps = [s1, s2];
  const dots = el('div', 'wdots');
  let at = 0;
  const btns = openDialog('Getting started', [...steps, dots], [
    ['Skip', '', () => { call(api().SetWelcomed()); }],
    ['Back', '', () => { if (at > 0) { at--; draw(); } return true; }],
    ['Next', 'primary', () => {
      if (at < steps.length - 1) { at++; draw(); return true; }
      call(api().SetWelcomed());
      setTimeout(startTour, 0); // the last Next is "Show me around"
    }],
  ]);
  btns[0].id = 'wSkip'; btns[1].id = 'wBack'; btns[2].id = 'wNext';
  dlgEscape = () => { call(api().SetWelcomed()); closeDialog(); };
  $('#dlg').classList.add('welcome');
  function draw() {
    steps.forEach((x, i) => { x.hidden = i !== at; });
    dots.textContent = 'Step ' + (at + 1) + ' of ' + steps.length;
    btns[1].hidden = at === 0;
    btns[0].textContent = at === steps.length - 1 ? 'Not now' : 'Skip';
    btns[2].textContent = at === steps.length - 1 ? 'Show me around' : 'Next';
  }
  draw();
}

// ---------- Tour: dims the window, lights one part, a card says what it does ----------
// (After the welcome guide; Settings > General "Show me around" starts it again.)
let tour = null;
function tourStops() {
  return [
    { at: '#btnParts', menu: true, side: 'left', title: 'Download all game parts',
      text: 'A game split into many parts? Paste the page that lists them (DataNodes, FuckingFast and others). SwiftGet finds every part and downloads them together.' },
    { at: '#omniForm', title: 'Videos in the quality you want',
      text: 'Paste a YouTube link, or one from 1,000+ other sites. You pick the quality, subtitles, or just the sound. Playlists and channels work too.' },
    { at: '#btnAdd', title: 'Torrents: only the files you need',
      text: 'Add a magnet link or a .torrent file, then tick just the files you want. "Only English" skips the other language packs in one click.' },
    { at: '#kinds', title: 'Everything in its own folder',
      text: 'Videos, music, programs and the rest go into their own folders. Pick other folders, for each kind or each site, in Settings.' },
    { at: '#btnSettings', title: 'SwiftGet in Chrome',
      text: 'Settings > Chrome adds SwiftGet to Chrome. Then Chrome hands it every download, and videos get a Download button.' },
    { at: '#btnSupport', title: 'Like SwiftGet?',
      text: 'It is free, with no ads. If it saves you time, the cup shows how you can support it.' },
  ].filter((x) => { const e = $(x.at); return e && !e.hidden && (x.menu || e.getClientRects().length); });
}
function startTour() {
  if (tour || dlgOpen) return;
  const stops = tourStops();
  if (!stops.length) return;
  const menu = $('#moreMenu');
  const root = el('div', 'tour'); root.id = 'tour';
  const hole = el('div', 'tourhole');
  const card = el('div', 'tourcard'); card.id = 'tourCard';
  card.setAttribute('role', 'dialog'); card.setAttribute('aria-modal', 'true'); card.setAttribute('aria-labelledby', 'tourTitle');
  const stepN = el('div', 'tourstep'); stepN.id = 'tourStep';
  const title = el('h3'); title.id = 'tourTitle';
  const text = el('p'); text.id = 'tourText';
  const dots = el('div', 'tourdots');
  stops.forEach(() => dots.append(el('i')));
  const skip = button('Skip tour', 'tourskip', () => end()); skip.id = 'tourSkip';
  const back = button('Back', 'small', () => { if (at > 0) go(at - 1); }); back.id = 'tourBack';
  const next = button('Next', 'small primary', () => { if (at < stops.length - 1) go(at + 1); else end(); }); next.id = 'tourNext';
  const foot = el('div', 'tourfoot'); foot.append(dots, skip, back, next);
  card.append(stepN, title, text, foot);
  root.append(hole, card);
  // Nothing behind the tour reacts while it shows (clicks, the More menu closing itself, shortcuts).
  for (const ev of ['mousedown', 'click', 'contextmenu', 'dblclick']) root.addEventListener(ev, (e) => { e.stopPropagation(); if (!card.contains(e.target)) e.preventDefault(); });
  const keys = (e) => {
    e.stopPropagation();
    if (e.key === 'Escape') { e.preventDefault(); end(); return; }
    if (e.key === 'ArrowRight') { e.preventDefault(); next.click(); return; }
    if (e.key === 'ArrowLeft') { e.preventDefault(); back.click(); return; }
    if (e.key === 'Tab') { // keep the keyboard inside the card
      const f = [skip, back, next].filter((b) => !b.hidden);
      const i = f.indexOf(document.activeElement);
      e.preventDefault();
      f[(i + (e.shiftKey ? f.length - 1 : 1)) % f.length].focus();
    }
  };
  document.addEventListener('keydown', keys, true);
  const lastFocused = document.activeElement;
  let at = 0, swapT = 0;
  const placeHole = () => {
    const t = $(stops[at].at);
    if (!t) return null;
    const r = t.getBoundingClientRect(), pad = 4;
    const x = Math.max(2, r.left - pad), y = Math.max(2, r.top - pad);
    const w = Math.min(innerWidth - 2, r.right + pad) - x, h = Math.min(innerHeight - 2, r.bottom + pad) - y;
    Object.assign(hole.style, { left: x + 'px', top: y + 'px', width: w + 'px', height: h + 'px' });
    return { x, y, w, h };
  };
  const placeCard = (b) => {
    if (!b) return;
    const W = innerWidth, H = innerHeight, cw = card.offsetWidth, ch = card.offsetHeight, gap = 14, m = 12;
    const fits = ([a, c]) => a >= m && c >= m && a + cw <= W - m && c + ch <= H - m;
    const left = [b.x - cw - gap, b.y], right = [b.x + b.w + gap, b.y];
    const belowR = [b.x + b.w - cw, b.y + b.h + gap], belowL = [b.x, b.y + b.h + gap], above = [b.x + b.w - cw, b.y - ch - gap];
    const tries = stops[at].side === 'left' ? [left, belowR, right, belowL, above] : [belowR, belowL, right, left, above];
    let p = tries.find(fits);
    if (!p) p = [Math.min(Math.max(m, b.x + b.w + gap), W - cw - m), Math.min(Math.max(m, b.y), H - ch - m)];
    card.style.left = Math.round(p[0]) + 'px'; card.style.top = Math.round(p[1]) + 'px';
  };
  const place = () => placeCard(placeHole());
  const fill = () => {
    const st = stops[at];
    stepN.textContent = 'Step ' + (at + 1) + ' of ' + stops.length;
    title.textContent = st.title; text.textContent = st.text;
  };
  const buttons = () => { // at once (only the words fade), so Back never lingers on the first stop
    [...dots.children].forEach((d, i) => d.classList.toggle('on', i === at));
    back.hidden = at === 0;
    next.textContent = at === stops.length - 1 ? 'Done' : 'Next';
  };
  const showMenu = (on) => { menu.hidden = !on; $('#btnMore').setAttribute('aria-expanded', String(on)); };
  function go(i) {
    at = i;
    showMenu(!!stops[at].menu);
    buttons();
    if (back.hidden && document.activeElement === back) next.focus();
    const b = placeHole();
    card.classList.add('fade');
    clearTimeout(swapT);
    swapT = setTimeout(() => { fill(); placeCard(b); card.classList.remove('fade'); next.focus(); }, 160);
  }
  function end() {
    if (!tour) return;
    clearInterval(tour.tick); clearTimeout(swapT);
    document.removeEventListener('keydown', keys, true);
    removeEventListener('resize', place);
    showMenu(false);
    root.remove();
    tour = null;
    if (lastFocused && lastFocused.focus) lastFocused.focus();
  }
  // First stop: everything in place before it shows (no gliding in from the corner).
  showMenu(!!stops[0].menu);
  root.classList.add('still');
  document.body.append(root);
  fill(); buttons(); place();
  requestAnimationFrame(() => requestAnimationFrame(() => root.classList.remove('still')));
  next.focus();
  addEventListener('resize', place);
  // The list changes underneath (counts, a box that must open): keep the light on its part, or step aside.
  tour = { end, tick: setInterval(() => { if (dlgOpen) end(); else placeHole(); }, 400) };
}

// Start (last, so everything above is ready).
waitForBridge(0);
