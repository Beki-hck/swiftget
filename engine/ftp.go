package engine

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/textproto"
	"strconv"
	"strings"
	"time"
)

// FTP links (ftp://host/path/file.zip) are read here and answered as if a web
// server had sent them, so the rest of SwiftGet (many connections, resume,
// checks) works the same. Each request is its own FTP session: log in (the
// username and password from the link or Settings, else "anonymous"),
// binary mode, SIZE, REST <start> and RETR. A range asks only for its bytes.

func ftpRoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	u := req.URL
	host := u.Host
	if u.Port() == "" {
		host = net.JoinHostPort(u.Hostname(), "21")
	}
	d := net.Dialer{Timeout: 20 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	fail := func(err error) (*http.Response, error) {
		stop()
		conn.Close()
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(60 * time.Second))
	tp := textproto.NewConn(conn)
	cmd := func(expect int, format string, args ...any) (int, string, error) {
		if format != "" {
			if err := tp.PrintfLine(format, args...); err != nil {
				return 0, "", err
			}
		}
		code, msg, err := tp.ReadResponse(expect)
		return code, msg, err
	}
	if _, _, err := cmd(2, ""); err != nil { // the greeting
		return fail(err)
	}
	user, pass := "anonymous", "anonymous@"
	if u.User != nil {
		user = u.User.Username()
		pass, _ = u.User.Password()
	}
	code, _, err := cmd(0, "USER %s", user)
	if err == nil && code == 331 {
		code, _, err = cmd(0, "PASS %s", pass)
	}
	if err != nil {
		return fail(err)
	}
	if code != 230 && code != 202 {
		return answer(req, 401, nil, nil, func() { stop(); conn.Close() })
	}
	if _, _, err := cmd(2, "TYPE I"); err != nil {
		return fail(err)
	}
	p := u.Path
	if p == "" || strings.HasSuffix(p, "/") {
		return answer(req, 404, nil, nil, func() { stop(); conn.Close() })
	}
	size := int64(-1)
	if code, msg, err := cmd(0, "SIZE %s", p); err == nil && code == 213 {
		size, _ = strconv.ParseInt(strings.TrimSpace(msg), 10, 64)
	} else if err == nil && code == 530 {
		return answer(req, 401, nil, nil, func() { stop(); conn.Close() })
	} else if err == nil && code == 550 {
		return answer(req, 404, nil, nil, func() { stop(); conn.Close() })
	}
	start, end, ranged := int64(0), size-1, false
	if r := req.Header.Get("Range"); r != "" && size >= 0 {
		if a, b, ok := parseRange(r, size); ok {
			start, end, ranged = a, b, true
		} else {
			h := http.Header{}
			h.Set("Content-Range", fmt.Sprintf("bytes */%d", size))
			return answer(req, 416, h, nil, func() { stop(); conn.Close() })
		}
	}
	if start > 0 {
		if code, _, err := cmd(0, "REST %d", start); err != nil || code != 350 {
			return fail(&fatalError{"This FTP server cannot send part of a file, so the download cannot resume."})
		}
	}
	dataAddr, err := ftpPassive(cmd, conn)
	if err != nil {
		return fail(err)
	}
	data, err := d.DialContext(ctx, "tcp", dataAddr)
	if err != nil {
		return fail(err)
	}
	stopData := context.AfterFunc(ctx, func() { data.Close() })
	code, _, err = cmd(0, "RETR %s", p)
	if err != nil || (code != 150 && code != 125) {
		stopData()
		data.Close()
		if err == nil && (code == 550 || code == 530) {
			st := 404
			if code == 530 {
				st = 401
			}
			return answer(req, st, nil, nil, func() { stop(); conn.Close() })
		}
		return fail(fmt.Errorf("the FTP server did not send the file (%d)", code))
	}
	_ = conn.SetDeadline(time.Time{})
	closeAll := func() {
		stopData()
		stop()
		data.Close()
		_ = tp.PrintfLine("QUIT")
		conn.Close()
	}
	h := http.Header{}
	h.Set("Accept-Ranges", "bytes")
	h.Set("Content-Type", "application/octet-stream")
	var body io.Reader = data
	n := int64(-1)
	if size >= 0 {
		n = end - start + 1
		body = io.LimitReader(data, n)
	}
	status := 200
	if ranged {
		status = 206
		h.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, size))
	}
	resp, _ := answer(req, status, h, body, closeAll)
	resp.ContentLength = n
	return resp, nil
}

// ftpPassive asks the server for a data connection address (EPSV, else PASV).
// The data connection always goes to the same server as the control one.
func ftpPassive(cmd func(int, string, ...any) (int, string, error), conn net.Conn) (string, error) {
	ip, _, _ := net.SplitHostPort(conn.RemoteAddr().String())
	if code, msg, err := cmd(0, "EPSV"); err == nil && code == 229 {
		// "Entering Extended Passive Mode (|||6446|)"
		if i := strings.Index(msg, "(|||"); i >= 0 {
			if j := strings.Index(msg[i+4:], "|"); j > 0 {
				return net.JoinHostPort(ip, msg[i+4:i+4+j]), nil
			}
		}
	} else if err != nil {
		return "", err
	}
	code, msg, err := cmd(0, "PASV")
	if err != nil {
		return "", err
	}
	if code != 227 {
		return "", fmt.Errorf("the FTP server refused a data connection (%d)", code)
	}
	// "Entering Passive Mode (h1,h2,h3,h4,p1,p2)"
	i, j := strings.Index(msg, "("), strings.Index(msg, ")")
	if i < 0 || j < i {
		return "", fmt.Errorf("the FTP server gave a strange answer")
	}
	f := strings.Split(msg[i+1:j], ",")
	if len(f) != 6 {
		return "", fmt.Errorf("the FTP server gave a strange answer")
	}
	p1, _ := strconv.Atoi(strings.TrimSpace(f[4]))
	p2, _ := strconv.Atoi(strings.TrimSpace(f[5]))
	return net.JoinHostPort(ip, strconv.Itoa(p1*256+p2)), nil
}

// parseRange reads "bytes=a-b" or "bytes=a-" for a file of size n.
func parseRange(r string, n int64) (int64, int64, bool) {
	r = strings.TrimPrefix(strings.TrimSpace(r), "bytes=")
	a, b, ok := strings.Cut(r, "-")
	if !ok || strings.Contains(r, ",") {
		return 0, 0, false
	}
	start, err := strconv.ParseInt(a, 10, 64)
	if err != nil || start < 0 || start >= n {
		return 0, 0, false
	}
	end := n - 1
	if b != "" {
		if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
			return 0, 0, false
		}
		if end > n-1 {
			end = n - 1
		}
	}
	return start, end, true
}

type closeBody struct {
	io.Reader
	close func()
}

func (c *closeBody) Close() error { c.close(); return nil }

func answer(req *http.Request, status int, h http.Header, body io.Reader, done func()) (*http.Response, error) {
	if h == nil {
		h = http.Header{}
	}
	if body == nil {
		body = strings.NewReader("")
		done()
		done = func() {}
	}
	return &http.Response{
		Status: fmt.Sprintf("%d %s", status, http.StatusText(status)), StatusCode: status,
		Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: h, Body: &closeBody{Reader: bufio.NewReaderSize(body, 64<<10), close: done},
		ContentLength: 0, Request: req,
	}, nil
}
