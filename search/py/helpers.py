# SwiftGet's stand-in for qBittorrent's helpers.py (what search plugins use
# to read web pages and download .torrent files).
import gzip
import html
import io
import os
import re
import tempfile
import urllib.parse
import urllib.request
import zlib

_UA = 'Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:128.0) Gecko/20100101 Firefox/128.0'


def getBrowserUserAgent():
    return _UA


headers = {'User-Agent': _UA}


def enable_socks_proxy(enable):  # qBittorrent's own proxy setting; not used by SwiftGet
    pass


def htmlentitydecode(s):
    return html.unescape(s)


def _open(url, custom_headers=None, request_data=None, ssl_context=None):
    h = dict(headers)
    h.update(custom_headers or {})
    data = request_data
    if isinstance(data, str):
        data = data.encode('utf-8')
    if isinstance(data, dict):
        data = urllib.parse.urlencode(data).encode('utf-8')
    req = urllib.request.Request(url, data=data, headers=h)
    return urllib.request.urlopen(req, timeout=30, context=ssl_context)


def _body(resp):
    raw = resp.read(32 * 1024 * 1024)
    enc = (resp.headers.get('Content-Encoding') or '').lower()
    if enc == 'gzip' or raw[:2] == b'\x1f\x8b':
        try:
            raw = gzip.GzipFile(fileobj=io.BytesIO(raw)).read()
        except OSError:
            pass
    elif enc == 'deflate':
        try:
            raw = zlib.decompress(raw, -zlib.MAX_WBITS)
        except zlib.error:
            pass
    return raw


def retrieve_url(url, custom_headers={}, request_data=None, ssl_context=None, unescape_html_entities=True):
    """Returns the page at url as text ('' when it could not be read)."""
    try:
        resp = _open(url, custom_headers, request_data, ssl_context)
    except Exception:
        return ''
    raw = _body(resp)
    charset = 'utf-8'
    m = re.search(r'charset=([\w-]+)', resp.headers.get('Content-Type') or '')
    if m:
        charset = m.group(1)
    try:
        text = raw.decode(charset, 'replace')
    except LookupError:
        text = raw.decode('utf-8', 'replace')
    if unescape_html_entities:
        text = html.unescape(text)
    return text


def download_file(url, referer=None, ssl_context=None):
    """Saves url in a temporary file; returns "<path> <url>"."""
    h = {}
    if referer is not None:
        h['referer'] = referer
    resp = _open(url, h, None, ssl_context)
    raw = _body(resp)
    fd, path = tempfile.mkstemp(suffix='.torrent', prefix='swiftget-')
    with os.fdopen(fd, 'wb') as f:
        f.write(raw)
    return path + ' ' + url
