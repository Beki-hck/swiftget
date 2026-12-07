# SwiftGet's stand-in for qBittorrent's novaprinter.py: search plugins call
# prettyPrinter() for each result; SwiftGet reads the lines it prints.
import json
import re
import sys


def anySizeToBytes(size_string):
    """Turns "1.5 GB", "700 MiB" or "123456" into a number of bytes (-1 = not known)."""
    if isinstance(size_string, (int, float)):
        return int(size_string)
    s = str(size_string).strip().replace(',', '')
    m = re.match(r'^([0-9.]+)\s*([A-Za-z]*)$', s)
    if not m:
        return -1
    try:
        n = float(m.group(1))
    except ValueError:
        return -1
    unit = m.group(2).upper()
    units = {'': 0, 'B': 0, 'K': 1, 'KB': 1, 'KIB': 1, 'M': 2, 'MB': 2, 'MIB': 2,
             'G': 3, 'GB': 3, 'GIB': 3, 'T': 4, 'TB': 4, 'TIB': 4}
    if unit not in units:
        return -1
    return int(n * (1024 ** units[unit]))


def _num(v):
    try:
        return int(str(v).replace(',', '').strip())
    except (TypeError, ValueError):
        return -1


def prettyPrinter(dictionary):
    d = dictionary or {}
    out = {
        'link': str(d.get('link', '')),
        'name': str(d.get('name', '')).replace('|', ' '),
        'size': anySizeToBytes(d.get('size', -1)),
        'seeds': _num(d.get('seeds', -1)),
        'leech': _num(d.get('leech', -1)),
        'engine_url': str(d.get('engine_url', '')),
        'desc_link': str(d.get('desc_link', '')),
        'pub_date': _num(d.get('pub_date', -1)),
    }
    sys.stdout.write('SGR ' + json.dumps(out, ensure_ascii=True) + '\n')
    sys.stdout.flush()
