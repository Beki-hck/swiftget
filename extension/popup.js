// SwiftGet extension, the little window under the toolbar button.
const $ = (id) => document.getElementById(id);

function show(s) {
  const st = $('status');
  st.classList.toggle('on', s.running && s.enabled);
  st.classList.toggle('off', !(s.running && s.enabled));
  if (!s.running) {
    $('stTitle').textContent = 'SwiftGet is not running';
    $('stText').textContent = 'Chrome downloads files itself until you start SwiftGet.';
  } else if (!s.enabled) {
    $('stTitle').textContent = 'Switched off';
    $('stText').textContent = 'Chrome downloads files itself. Switch it on below.';
  } else {
    $('stTitle').textContent = 'Connected to SwiftGet';
    $('stText').textContent = 'Files you download in Chrome go to SwiftGet.';
  }
  $('enabled').checked = s.enabled;
  $('grab').disabled = !s.running;
  $('sent').textContent = s.sent;
  requestAnimationFrame(() => document.body.classList.add('ready')); // slide only when clicked, not on opening
}

function refresh() {
  chrome.runtime.sendMessage({ type: 'status' }, (s) => { if (s) show(s); });
}

$('enabled').addEventListener('change', async (e) => {
  await chrome.storage.local.set({ enabled: e.target.checked });
  chrome.storage.local.get({ videoButton: true }).then((p) => { $('videoButton').checked = p.videoButton; });
$('videoButton').addEventListener('change', (e) => chrome.storage.local.set({ videoButton: e.target.checked }));

refresh();
});

$('grab').addEventListener('click', () => {
  $('grab').disabled = true;
  const m = $('grabMsg');
  m.hidden = false; m.className = 'grabmsg'; m.textContent = 'Sending the page to SwiftGet…';
  chrome.runtime.sendMessage({ type: 'grab' }, (r) => {
    $('grab').disabled = false;
    if (r && r.ok) { m.className = 'grabmsg ok'; m.textContent = 'Done. Choose what to keep in the SwiftGet window.'; }
    else m.textContent = (r && r.error) || 'Something went wrong.';
  });
});

chrome.storage.local.get({ videoButton: true }).then((p) => { $('videoButton').checked = p.videoButton; });
$('videoButton').addEventListener('change', (e) => chrome.storage.local.set({ videoButton: e.target.checked }));

refresh();
