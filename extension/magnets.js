// SwiftGet extension: magnet links.
//
// When you click a magnet link (a torrent's link), SwiftGet opens its torrent
// box, where you tick the files you want. Only real clicks count; nothing is
// done to a page by itself. If SwiftGet is not running (or catching is
// switched off in the popup), the link goes on to Chrome as usual.
(() => {
  if (window.__swiftgetMagnets) return;
  window.__swiftgetMagnets = true;

  function magnetOf(e) {
    const path = e.composedPath ? e.composedPath() : [e.target];
    for (const n of path) {
      if (n && n.tagName === 'A' && typeof n.href === 'string' && /^magnet:\?/i.test(n.href)) return n.href;
    }
    return '';
  }

  document.addEventListener('click', (e) => {
    if (!e.isTrusted || e.button !== 0 || e.ctrlKey || e.shiftKey || e.altKey || e.metaKey || e.defaultPrevented) return;
    const link = magnetOf(e);
    if (!link || !(chrome.runtime && chrome.runtime.id)) return; // the extension was updated since this page opened: Chrome takes the link
    e.preventDefault();
    e.stopPropagation();
    chrome.runtime.sendMessage({ type: 'magnet', link }).then((r) => {
      if (!r || !r.ok) location.href = link; // let Chrome hand it on as usual
    }, () => { location.href = link; });
  }, true);
})();
