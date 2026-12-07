// SwiftGet: goes through a file host's page (put into the background tab
// SwiftGet opened). Every second it looks at the page: it waits out
// countdowns, presses the free "Continue" / "Download" buttons (never
// "Premium", "Sign in", ads or apps), and when the page asks for a check only
// a person can do (a CAPTCHA), it asks you. The download itself is caught by
// the background part, which hands the real link to SwiftGet.
//
// It learns sites (user request, 7 Dec: "adapt to sites"): when it cannot find the
// button on a page, it asks you once to click it in Chrome. The buttons pressed
// on the way to a file that really came are remembered for that site (in the
// extension's own storage), so the next page of that site goes by itself.
(() => {
  if (window.__swiftgetRunner) return;
  window.__swiftgetRunner = true;

  const GOOD = /(free\s*download|download|continue|get\s*(the\s*)?(download\s*)?link|create\s*(download\s*)?link|generate|proceed|slow\s*download|start\s*download|go\s*to\s*download)/i;
  const BAD = /(premium|upgrade|\bbuy\b|purchase|subscri|sign\s*(in|up)|log\s*in|register|fast\s*download\s*with|high[\s-]*speed|\bvpn\b|torrent|desktop\s*app|\bapp\b|install|extension|report|abuse|share|\bapk\b|watch|stream|\bplay\b|\bads?\b|sponsor|offer|casino|bet)/i;
  const CHECK = '.g-recaptcha, .h-captcha, .cf-turnstile, iframe[src*="recaptcha"], iframe[src*="hcaptcha"], iframe[src*="challenges.cloudflare"], iframe[src*="turnstile"]';
  const CHECK_DONE = '[name="g-recaptcha-response"], [name="h-captcha-response"], [name="cf-turnstile-response"]';
  const GONE = /(file\s*(was|has\s*been)?\s*(deleted|removed)|file\s*(is\s*)?(not\s*found|does\s*not\s*exist|no\s*longer\s*(available|exists))|no\s*such\s*file|this\s*file\s*is\s*unavailable)/i;
  const PAID = /(only\s*(available\s*)?(for|to)\s*premium|premium\s*(users|members|accounts?)\s*only|file\s*is\s*too\s*(big|large)\s*for\s*free|requires?\s*a?\s*premium)/i;
  const LIMIT = /(download\s*limit|reached\s*(the|your)\s*(daily\s*|hourly\s*)?limit|(have|must|need)\s*to\s*wait\s*(\d+)\s*(sec|min|hour)|try\s*again\s*in\s*(\d+)\s*(sec|min|hour))/i;
  // Buttons. Some hosts' buttons are links with no address that a script works
  // (FuckingFast: <a hx-post=...>DOWNLOAD</a>), so those count too.
  const PRESS = 'a[href], a[hx-post], a[hx-get], a[onclick], a[data-href], a[data-url], a[class*="button" i], a[class*="btn" i], button, input[type=submit], input[type=button], [role=button]';
  const COUNT = /(\d+)\s*(s|sec|secs|seconds)\b/i;

  const host = location.hostname.replace(/^www\./, '').toLowerCase();
  let learned = []; // buttons that led to the file on this site before
  let askAfter = 45000; // no button found for this long: ask the person to show it
  try {
    chrome.storage.local.get(['learned', 'testAskAfter']).then((s) => {
      learned = (s.learned || {})[host] || [];
      if (s.testAskAfter) askAfter = s.testAskAfter;
    }).catch(() => {});
    chrome.storage.onChanged.addListener((c, area) => {
      if (area === 'local' && c.learned) learned = (c.learned.newValue || {})[host] || [];
    });
  } catch { /* the extension reloaded */ }

  const tried = new Map(); // element -> [times pressed, last time]
  let lastPress = 0;
  let lastCount = '';
  let asked = false;
  let ended = false;
  let lastNote = '';
  const started = Date.now();
  let lastProgress = Date.now(); // last press or countdown
  let teaching = false; // asked the person to click the button

  // What a button looks like, to know it again on the next page of the site
  // (numbers left out: they change from file to file).
  const plain = (t) => t.toLowerCase().replace(/\d+/g, '#').slice(0, 60);
  function sigOf(el) {
    return {
      tag: el.tagName.toLowerCase(), text: plain(label(el)),
      id: /\d{3,}/.test(el.id || '') ? '' : (el.id || ''),
      cls: [...el.classList].filter((c) => !/\d{3,}/.test(c)).slice(0, 3).join(' '),
    };
  }
  function sameButton(el, s) {
    if (el.tagName.toLowerCase() !== s.tag) return false;
    if (s.id && el.id === s.id) return true;
    if (s.text) return plain(label(el)) === s.text;
    return !!s.cls && [...el.classList].filter((c) => !/\d{3,}/.test(c)).slice(0, 3).join(' ') === s.cls;
  }
  function learnedButtons() {
    if (!learned.length) return [];
    return [...document.querySelectorAll(learned.map((s) => s.tag).filter((t) => /^[a-z][a-z0-9-]*$/.test(t)).join(',') || 'x-none')]
      .filter((el) => learned.some((s) => sameButton(el, s)) && visible(el) && !/premium|upgrade|signup|register|login/i.test(el.href || ''));
  }
  // The person shows the button: any real click on this page (SwiftGet opened
  // it), but not the "I am a person" check or tick boxes and text fields.
  document.addEventListener('click', (e) => {
    if (!e.isTrusted || !(e.target instanceof Element) || waitingForPerson()) return;
    if (e.target.closest('input:not([type=submit]):not([type=button]), textarea, select, label, ' + CHECK)) return;
    const el = e.target.closest(PRESS) || e.target.closest('[onclick], [tabindex], [class], [id]') || e.target;
    teaching = false;
    lastProgress = Date.now();
    tell({ kind: 'pressed', sig: sigOf(el), person: true });
    note('Thanks! SwiftGet will remember this button on ' + host + '…');
  }, true);
  function press(el) {
    lastPress = lastProgress = Date.now();
    tell({ kind: 'pressed', sig: sigOf(el) });
    if (teaching) teaching = false;
    note('Pressed "' + (label(el) || el.tagName.toLowerCase()) + '" on ' + location.hostname + '…');
    setTimeout(() => el.click(), 150); // after the background knows, so a pop-up it opens is closed
  }
  function stuck() {
    if (teaching || Date.now() - lastProgress < askAfter) return false;
    teaching = true;
    tell({ kind: 'needYou', text: 'SwiftGet cannot find the download button on ' + host + '. Please click it once in Chrome; SwiftGet remembers it for this site.' });
    return true;
  }

  function tell(m) { try { chrome.runtime.sendMessage({ type: 'hostpage', ...m }); } catch { /* the extension reloaded */ } }
  function note(text) { if (text !== lastNote) { lastNote = text; tell({ kind: 'note', text }); } }
  function visible(el) {
    if (!el || !el.isConnected || el.closest('[hidden]')) return false;
    const r = el.getBoundingClientRect();
    const s = getComputedStyle(el);
    return r.width > 1 && r.height > 1 && s.visibility !== 'hidden' && s.display !== 'none' && Number(s.opacity) > 0.05;
  }
  function label(el) { return (el.innerText || el.value || el.getAttribute('aria-label') || el.title || '').replace(/\s+/g, ' ').trim().slice(0, 80); }
  function enabled(el) { return !el.disabled && el.getAttribute('aria-disabled') !== 'true' && !/\bdisabled\b/.test(el.className || ''); }
  function waitingForPerson() {
    if (/just a moment|attention required|verify you are human/i.test(document.title) && Date.now() - started > 15000) return true;
    if (![...document.querySelectorAll(CHECK)].some(visible)) return false;
    const done = [...document.querySelectorAll(CHECK_DONE)].some((i) => i.value);
    return !done;
  }
  function seconds(n, unit) { n = Number(n) || 1; return /hour/i.test(unit) ? n * 3600 : /min/i.test(unit) ? n * 60 : n; }

  function look() {
    if (ended || !document.body) return;
    const text = document.body.innerText || '';
    if (PAID.test(text)) {
      ended = true;
      tell({ kind: 'failed', again: false, text: location.hostname + ' only gives this file to paying (Premium) accounts. SwiftGet does not get around that.' });
      return;
    }
    const lim = text.match(LIMIT);
    if (lim) {
      ended = true;
      const wait = lim[5] ? seconds(lim[5], lim[6]) : lim[7] ? seconds(lim[7], lim[8]) : 600;
      tell({ kind: 'failed', again: true, wait: Math.min(Math.max(wait, 30), 6 * 3600), text: location.hostname + ' asks to wait before the next free download; SwiftGet tries again then.' });
      return;
    }
    if (waitingForPerson()) {
      if (!asked) { asked = true; tell({ kind: 'needYou', text: 'Please do the "I am a person" check on ' + location.hostname + ' in Chrome. SwiftGet carries on by itself after that.' }); }
      return;
    }
    if (asked) { asked = false; note('Thanks! Carrying on…'); }
    const els = [...document.querySelectorAll(PRESS)]
      .filter((el) => {
        const l = label(el);
        const href = el.href || '';
        return l && GOOD.test(l) && !BAD.test(l) && !/premium|upgrade|\/app\b|signup|register|login/i.test(href) && !/^javascript:void|^#$/.test(el.getAttribute('href') || 'x') && visible(el);
      });
    const known = learnedButtons().filter((el) => !els.includes(el));
    const ready = [...known, ...els].filter(enabled);
    if (!ready.length && GONE.test(text) && text.length < 6000) {
      ended = true;
      tell({ kind: 'failed', again: false, text: 'The file is no longer on ' + location.hostname + ' (it was removed).' });
      return;
    }
    if (!ready.length) {
      const m = text.match(COUNT);
      if (m && m[1] !== lastCount) { lastCount = m[1]; lastProgress = Date.now(); } // a countdown that moves
      if (stuck()) return;
      if (!teaching) note(els.length || m ? 'Waiting out the countdown on ' + location.hostname + '…' : 'Looking for the download button on ' + location.hostname + '…');
      return;
    }
    const score = (el) => (known.includes(el) ? 10 : 0) + (/download/i.test(label(el)) ? 2 : 1) + (el.href && /\.(rar|zip|7z|bin|exe|iso|\d{3})(\?|#|$)/i.test(el.href) ? 3 : 0);
    ready.sort((a, b) => score(b) - score(a));
    const now = Date.now();
    if (now - lastPress < 2500) return;
    for (const el of ready) {
      const [times, when] = tried.get(el) || [0, 0];
      if (times >= 3 || (times && now - when < 10000)) continue;
      tried.set(el, [times + 1, now]);
      press(el);
      return;
    }
    stuck(); // every button was pressed and nothing came
  }
  setInterval(look, 1000);
  setTimeout(look, 300);
})();
