package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// What the daemon may ask an OpenCode server. The server's interface is far
// wider than this (it writes files, runs commands, hands out credentials);
// a request that is not in this table is not sent, whatever asked for it.
var allowed = []struct {
	method string
	path   *regexp.Regexp
}{
	{http.MethodGet, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/permission$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/permission/per_[A-Za-z0-9]{1,64}/reply$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/form$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/form/frm_[A-Za-z0-9]{1,64}$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/form/frm_[A-Za-z0-9]{1,64}/reply$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/prompt$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/interrupt$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/agent$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/session/ses_[A-Za-z0-9]{1,64}/model$`)},
	{http.MethodPost, regexp.MustCompile(`^/api/session$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/agent$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/model$`)},
	{http.MethodGet, regexp.MustCompile(`^/api/provider$`)},
}

var (
	permissionID = regexp.MustCompile(`^per_[A-Za-z0-9]{1,64}$`)
	formID       = regexp.MustCompile(`^frm_[A-Za-z0-9]{1,64}$`)
)

// listed are the requests whose answer is that of one folder: the agents,
// models and services there. The server answers for the folder it was
// started in when none is named, and loads that folder to do so, though the
// session asked about may have moved to another: these are never sent
// without the folder they are about.
var listed = map[string]bool{"/api/agent": true, "/api/model": true, "/api/provider": true}

// folderQuery names a folder to the server, as it wants it. A folder is an
// absolute path, taken from the CLI's own records.
func folderQuery(dir string) (string, error) {
	if !filepath.IsAbs(dir) || strings.ContainsAny(dir, "\x00\r\n") {
		return "", errors.New("the session's folder is not known")
	}
	return url.Values{"location[directory]": {dir}}.Encode(), nil
}

func permitted(method, path string) bool {
	for _, a := range allowed {
		if a.method == method && a.path.MatchString(path) {
			return true
		}
	}
	return false
}

const (
	apiTimeout = 5 * time.Second
	apiMaxBody = 4 << 20
	apiUser    = "opencode"
)

// errStatus is a reply the server gave that is not success.
type errStatus struct {
	code int
	body string
}

func (e *errStatus) Error() string {
	if e.body != "" {
		return fmt.Sprintf("OpenCode answered %d: %s", e.code, e.body)
	}
	return fmt.Sprintf("OpenCode answered %d", e.code)
}

// call sends one request about a session to the server at ep.
func (ep *endpoint) call(ctx context.Context, method, path string, body, out any) error {
	if listed[path] {
		return fmt.Errorf("request %s %s names no folder", method, path)
	}
	return ep.send(ctx, method, path, "", body, out)
}

// callAt asks the server at ep for one of its lists, as they are in dir.
func (ep *endpoint) callAt(ctx context.Context, dir, path string, out any) error {
	if !listed[path] {
		return fmt.Errorf("request %s is not a list of a folder", path)
	}
	query, err := folderQuery(dir)
	if err != nil {
		return err
	}
	return ep.send(ctx, http.MethodGet, path, query, nil, out)
}

// send makes one request. Whatever the URL would resolve to, the
// connection goes to 127.0.0.1 and the port that server process listens
// on; no proxy is used and no redirect followed.
func (ep *endpoint) send(ctx context.Context, method, path, query string, body, out any) error {
	if !permitted(method, path) {
		return fmt.Errorf("request %s %s is not one the daemon makes", method, path)
	}
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	ctx, cancel := context.WithTimeout(ctx, apiTimeout)
	defer cancel()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(ep.port))
	target := "http://" + addr + path
	if query != "" {
		target += "?" + query
	}
	req, err := http.NewRequestWithContext(ctx, method, target, rd)
	if err != nil {
		return err
	}
	req.SetBasicAuth(apiUser, ep.pass)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	hc := &http.Client{
		Transport: &http.Transport{
			Proxy: nil,
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, "tcp4", addr)
			},
			DisableKeepAlives:     true,
			ResponseHeaderTimeout: apiTimeout,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := hc.Do(req)
	if err != nil {
		// Nobody listens there any more, or it does not answer: what was
		// known of the server is read again next time.
		dropEndpoint(ep.pid)
		var ne net.Error
		if errors.As(err, &ne) || errors.Is(err, context.DeadlineExceeded) {
			return unreachable("the server does not answer")
		}
		return unreachable("the server refused the connection")
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, apiMaxBody))
	if err != nil {
		return err
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		dropEndpoint(ep.pid)
		return unreachable("the server did not take its password")
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		msg := string(b)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return &errStatus{code: resp.StatusCode, body: msg}
	}
	if out != nil && len(b) > 0 {
		return json.Unmarshal(b, out)
	}
	return nil
}
