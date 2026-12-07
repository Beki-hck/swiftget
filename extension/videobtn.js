// SwiftGet extension: the small download button on videos.
//
// It only appears while the mouse is over a video (top right corner, never in
// fullscreen), and nothing is sent anywhere until you click it. The click asks
// SwiftGet which qualities the video has; you pick one and SwiftGet downloads
// it. "More choices" opens SwiftGet's full video box (subtitles, a piece of
// the video, the folder).
(() => {
  if (window.__swiftgetVideoButton) return;
  window.__swiftgetVideoButton = true;

  const MIN_W = 200, MIN_H = 110;
  let on = true;
  let shadow = 'closed'; // the page cannot reach into the button (only the automatic tests open it)
  chrome.storage.local.get({ videoButton: true, testShadow: false }).then((p) => {
    on = p.videoButton;
    if (p.testShadow) shadow = 'open';
    if (!on) hide(true);
  }, () => {});
  chrome.storage.onChanged.addListener((c) => {
    if (c.videoButton) { on = c.videoButton.newValue !== false; if (!on) hide(true); }
  });

  let host = null, root = null, btn = null, menu = null, xbtn = null;
  const dismissed = new WeakSet(); // videos whose button was closed with ×
  let video = null; // the video the button belongs to
  let open = false; // the menu is open
  let hideTimer = 0;

  function build() {
    if (host) return;
    host = document.createElement('swiftget-video-button');
    host.style.cssText = 'all:initial;position:fixed;top:0;left:0;width:0;height:0;z-index:2147483647;';
    root = host.attachShadow({ mode: shadow });
    root.innerHTML = `<style>
      :host { all: initial; }
      * { box-sizing: border-box; font-family: "Segoe UI Variable Text", "Segoe UI", system-ui, sans-serif; }
      .b { position: fixed; display: none; align-items: center; gap: 6px; height: 30px; padding: 0 11px 0 9px;
        border: 1px solid rgba(127,184,255,.55); border-radius: 15px; background: rgba(25,30,41,.92); color: #e6eaf2;
        font-size: 12.5px; font-weight: 600; cursor: pointer; box-shadow: 0 2px 10px rgba(0,0,0,.35); line-height: 1; }
      .b:hover { background: #232a39; border-color: #7fb8ff; }
      .x { position: fixed; display: none; width: 24px; height: 24px; padding: 0; border: 1px solid rgba(127,184,255,.35); border-radius: 12px;
        background: rgba(25,30,41,.92); color: #c9d1e0; font-size: 15px; line-height: 20px; text-align: center; cursor: pointer;
        box-shadow: 0 2px 10px rgba(0,0,0,.35); }
      .x:hover { background: #232a39; color: #fff; border-color: #7fb8ff; }
      .b:focus-visible { outline: 2px solid #7fb8ff; outline-offset: 2px; }
      .b svg { width: 15px; height: 15px; flex: none; }
      .m { position: fixed; display: none; width: 280px; max-height: 360px; overflow: auto; padding: 8px;
        background: #222938; border: 1px solid #2f3749; border-radius: 10px; color: #e6eaf2; font-size: 13px;
        box-shadow: 0 8px 28px rgba(0,0,0,.45); }
      .t { font-weight: 600; padding: 4px 6px 2px; white-space: nowrap; overflow: hidden; text-overflow: ellipsis; }
      .s { color: #8c96ab; font-size: 12px; padding: 0 6px 6px; }
      .q { display: flex; justify-content: space-between; width: 100%; padding: 7px 8px; border: 0; border-radius: 6px;
        background: transparent; color: #e6eaf2; font-size: 13px; text-align: left; cursor: pointer; }
      .q:hover, .q:focus-visible { background: #2c3446; outline: none; }
      .q span { color: #8c96ab; font-family: Bahnschrift, "Segoe UI", sans-serif; font-size: 12px; }
      .q.d { box-shadow: inset 3px 0 0 #7fb8ff; }
      .more { display: block; width: 100%; margin-top: 4px; padding: 7px 8px; border: 0; border-top: 1px solid #2f3749;
        border-radius: 0 0 6px 6px; background: transparent; color: #7fb8ff; font-size: 12.5px; text-align: left; cursor: pointer; }
      .more:hover { text-decoration: underline; }
      .w { padding: 10px 6px; color: #8c96ab; }
      .e { padding: 8px 6px; color: #e9c57f; }
      .ok { padding: 10px 6px; color: #6fdcbc; }
    </style>
    <button class="b" type="button" title="Download this video with SwiftGet"><svg viewBox="0 0 16 16" fill="none" stroke="#7fb8ff" stroke-width="1.8" stroke-linecap="round" stroke-linejoin="round"><path d="M8 2v8M4.5 6.8 8 10.3l3.5-3.5M3 13.5h10"/></svg>Download</button>
    <button class="x" type="button" title="Hide the button on this video" aria-label="Hide the Download button on this video">×</button>
    <div class="m" role="menu"></div>`;
    btn = root.querySelector('.b');
    menu = root.querySelector('.m');
    xbtn = root.querySelector('.x');
    xbtn.addEventListener('click', (e) => {
      e.preventDefault(); e.stopPropagation();
      if (!e.isTrusted) return;
      if (video) dismissed.add(video); // until the page is opened again
      hide(true);
    });
    btn.addEventListener('click', (e) => {
      e.preventDefault(); e.stopPropagation();
      if (!e.isTrusted) return; // only a real click, never one made by the page's scripts
      if (open) closeMenu(); else look();
    });
    for (const ev of ['mousedown', 'pointerdown', 'mouseup', 'pointerup', 'dblclick']) {
      host.addEventListener(ev, (e) => e.stopPropagation()); // the player under it must not pause or go fullscreen
    }
    host.addEventListener('mouseenter', () => clearTimeout(hideTimer));
    (document.body || document.documentElement).appendChild(host);
  }

  function hide(now) {
    clearTimeout(hideTimer);
    const go = () => { if (open) return; if (btn) btn.style.display = 'none'; if (xbtn) xbtn.style.display = 'none'; video = null; };
    if (now) { open = false; if (menu) menu.style.display = 'none'; go(); } else hideTimer = setTimeout(go, 600);
  }

  function place() {
    if (!video || !btn) return;
    const r = video.getBoundingClientRect();
    if (r.width < MIN_W || r.height < MIN_H || document.fullscreenElement || document.webkitFullscreenElement) { hide(true); return; }
    const bw = btn.offsetWidth || 104;
    const xw = 24, gap = 4;
    const top = Math.max(4, Math.min(r.top + 10, innerHeight - 40));
    const left = Math.max(4, Math.min(r.right - bw - xw - gap - 10, innerWidth - bw - xw - gap - 4));
    btn.style.top = top + 'px';
    btn.style.left = left + 'px';
    xbtn.style.top = (top + 3) + 'px';
    xbtn.style.left = (left + bw + gap) + 'px';
    if (open) {
      menu.style.top = (top + 36) + 'px';
      menu.style.left = Math.max(4, Math.min(left + bw - 280, innerWidth - 284)) + 'px';
    }
  }

  // On YouTube, only on a video's own page (not on the little previews that
  // play when you point at a picture in a list).
  function videoPage() {
    if (!/(^|\.)youtube(-nocookie)?\.com$/i.test(location.hostname)) return true;
    return /^\/(watch|shorts\/|embed\/|live\/)/.test(location.pathname);
  }

  // The biggest video under the mouse.
  function videoAt(x, y) {
    if (!videoPage()) return null;
    let best = null, area = 0;
    for (const v of document.getElementsByTagName('video')) {
      const r = v.getBoundingClientRect();
      if (r.width < MIN_W || r.height < MIN_H || x < r.left || x > r.right || y < r.top || y > r.bottom || dismissed.has(v)) continue;
      const st = getComputedStyle(v);
      if (st.visibility === 'hidden' || st.display === 'none' || +st.opacity === 0) continue;
      if (r.width * r.height > area) { best = v; area = r.width * r.height; }
    }
    return best;
  }

  let pending = false, mx = 0, my = 0;
  document.addEventListener('mousemove', (e) => {
    mx = e.clientX; my = e.clientY;
    if (pending || !on) return;
    pending = true;
    requestAnimationFrame(() => {
      pending = false;
      if (open) return;
      const v = videoAt(mx, my);
      if (v && !document.fullscreenElement && !document.webkitFullscreenElement) {
        build();
        clearTimeout(hideTimer);
        video = v;
        btn.style.display = 'flex';
        xbtn.style.display = 'block';
        place();
      } else if (video && btn && btn.style.display !== 'none') {
        const r = btn.getBoundingClientRect(), xr = xbtn.getBoundingClientRect();
        const overBtn = mx >= r.left - 6 && mx <= Math.max(r.right, xr.right) + 6 && my >= r.top - 6 && my <= r.bottom + 6;
        if (!overBtn) hide(false);
      }
    });
  }, { passive: true, capture: true });
  document.addEventListener('fullscreenchange', () => hide(true));
  document.addEventListener('webkitfullscreenchange', () => hide(true));
  addEventListener('scroll', () => { if (video) place(); }, { passive: true, capture: true });
  addEventListener('resize', () => { if (video) place(); }, { passive: true });
  document.addEventListener('keydown', (e) => { if (e.key === 'Escape' && open) closeMenu(); }, true);
  document.addEventListener('mousedown', (e) => { if (open && !e.composedPath().includes(host)) closeMenu(); }, true);

  function closeMenu() {
    open = false;
    if (menu) menu.style.display = 'none';
    hide(false);
  }

  function say(cls, text) {
    menu.textContent = '';
    const d = document.createElement('div');
    d.className = cls;
    d.textContent = text;
    menu.appendChild(d);
    return d;
  }

  function size(n) {
    if (!n) return '';
    const u = ['B', 'KB', 'MB', 'GB'];
    let i = 0;
    while (n >= 1024 && i < u.length - 1) { n /= 1024; i++; }
    return (i >= 2 ? n.toFixed(n < 10 ? 1 : 0) : Math.round(n)) + ' ' + u[i];
  }

  function ask(msg) {
    return new Promise((res) => {
      try { chrome.runtime.sendMessage(msg, (r) => res(r || { ok: false, error: chrome.runtime.lastError ? 'The SwiftGet extension was reloaded. Reload this page, then try again.' : 'No answer.' })); }
      catch { res({ ok: false, error: 'The SwiftGet extension was reloaded. Reload this page, then try again.' }); }
    });
  }

  async function look() {
    if (!video) return;
    open = true;
    menu.style.display = 'block';
    place();
    say('w', 'Asking SwiftGet about this video…');
    const src = video.currentSrc || video.src || '';
    const r = await ask({ type: 'videoLook', page: location.href, title: document.title, src: /^https?:/i.test(src) ? src : '' });
    if (!open) return;
    if (!r.ok) { say('e', r.error || 'Something went wrong.'); return; }
    draw(r.view);
  }

  function draw(v) {
    menu.textContent = '';
    const t = document.createElement('div');
    t.className = 't'; t.textContent = v.title; t.title = v.title;
    const s = document.createElement('div');
    s.className = 's'; s.textContent = 'Choose a quality' + (v.site ? ' · ' + v.site : '');
    menu.append(t, s);
    for (const c of v.choices) {
      const b = document.createElement('button');
      b.type = 'button';
      b.className = 'q' + (c.id === v.default ? ' d' : '');
      b.dataset.q = c.id;
      b.setAttribute('role', 'menuitem');
      b.textContent = c.label;
      const z = document.createElement('span');
      z.textContent = c.size ? (c.audio ? '' : '≈ ') + size(c.size) : '';
      if (z.textContent) b.appendChild(z);
      b.addEventListener('click', (e) => { if (e.isTrusted) add(v, c); });
      menu.appendChild(b);
    }
    const more = document.createElement('button');
    more.type = 'button'; more.className = 'more';
    more.textContent = 'More choices (subtitles, a piece of it, folder)…';
    more.addEventListener('click', async (e) => {
      if (!e.isTrusted) return;
      const r = await ask({ type: 'videoBox', token: v.token });
      if (r.ok) { say('ok', 'Opened in the SwiftGet window.'); setTimeout(closeMenu, 1500); } else say('e', r.error || 'Something went wrong.');
    });
    menu.appendChild(more);
    const first = menu.querySelector('.q.d') || menu.querySelector('.q');
    if (first) first.focus({ preventScroll: true });
  }

  async function add(v, c) {
    say('w', 'Sending to SwiftGet…');
    const r = await ask({ type: 'videoAdd', token: v.token, quality: c.id });
    if (!open) return;
    if (!r.ok) { say('e', r.error || 'Something went wrong.'); return; }
    say('ok', 'Downloading in SwiftGet: ' + c.label + '.');
    setTimeout(closeMenu, 2200);
  }
})();
