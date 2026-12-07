# Runs one qBittorrent-style search plugin for SwiftGet.
#   runner.py info     <plugin.py>
#   runner.py search   <plugin.py> <category> <words>
#   runner.py download <plugin.py> <link>
import importlib.util
import json
import os
import socket
import sys
import urllib.parse

HERE = os.path.dirname(os.path.abspath(__file__))
sys.path.insert(0, HERE)  # SwiftGet's helpers.py and novaprinter.py come first
try:
    sys.stdout.reconfigure(encoding='utf-8')
except Exception:
    pass
socket.setdefaulttimeout(30)


def load(path):
    name = os.path.splitext(os.path.basename(path))[0]
    sys.path.insert(1, os.path.dirname(os.path.abspath(path)))
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    cls = getattr(mod, name, None)
    if cls is None:
        raise SystemExit('ERR This file has no search plugin named "%s" inside.' % name)
    return cls()


def main():
    if len(sys.argv) < 3:
        raise SystemExit('ERR runner needs a mode and a plugin')
    mode, path = sys.argv[1], sys.argv[2]
    eng = load(path)
    if mode == 'info':
        cats = getattr(eng, 'supported_categories', {}) or {}
        print('SGI ' + json.dumps({
            'name': str(getattr(eng, 'name', '') or ''),
            'url': str(getattr(eng, 'url', '') or ''),
            'cats': sorted(str(k) for k in cats.keys()),
            'download': callable(getattr(eng, 'download_torrent', None)),
        }))
    elif mode == 'search':
        cat, words = sys.argv[3], ' '.join(sys.argv[4:])
        cats = getattr(eng, 'supported_categories', {}) or {}
        if cat not in cats:
            cat = 'all'
        eng.search(urllib.parse.quote(words), cat)
    elif mode == 'download':
        eng.download_torrent(sys.argv[3])
    sys.stdout.flush()


if __name__ == '__main__':
    main()
