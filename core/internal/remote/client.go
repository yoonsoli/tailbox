package remote

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"tailbox/internal/server"
	"tailbox/internal/tree"
)

// ErrUnauthorized: the server refused our token or Tailscale identity (HTTP 401/403).
var ErrUnauthorized = errors.New("not allowed by the remote")

// Client speaks the drive server protocol over HTTP. Every transport (SSH
// tunnel, tailscale serve, in-process test server) is a Client with a
// different base URL and credentials.
type Client struct {
	base   string
	token  string
	prefix string
	hc     *http.Client
	stall  time.Duration

	dead    <-chan struct{}
	whyDead func() error
	onClose func() error
	once    sync.Once
}

func newClient(base, token, prefix string) *Client {
	tr := &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 15 * time.Second}).DialContext,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 90 * time.Second, // > the 25 s long poll and the server's fsync of a big upload
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   8,
		ForceAttemptHTTP2:     true,
		ExpectContinueTimeout: time.Second,
	}
	return &Client{
		base:   strings.TrimSuffix(base, "/"),
		token:  token,
		prefix: strings.Trim(prefix, "/"),
		hc:     &http.Client{Transport: tr},
		stall:  60 * time.Second,
	}
}

// Dir serves root from an in-process drive server on a loopback port (tests).
// The folder is initialized, as the add-drive wizard would.
func Dir(root string) (Remote, error) {
	token := randHex(16)
	srv, err := server.New(server.Config{Root: root, Token: token, Version: "test"})
	if err != nil {
		return nil, err
	}
	if err := srv.Init(); err != nil {
		srv.Close()
		return nil, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		srv.Close()
		return nil, err
	}
	hs := &http.Server{Handler: srv}
	go hs.Serve(ln)
	c := newClient("http://"+ln.Addr().String(), token, "")
	c.onClose = func() error { hs.Close(); return srv.Close() }
	return c, nil
}

// Tailscale reaches a shared Mac through tailscale serve
// (https://peer.tailnet.ts.net:10443[/subfolder]). Tailscale identifies us; no token.
func Tailscale(rawURL string) (Remote, error) { return HTTP(rawURL, "") }

// HTTP reaches a drive server at rawURL (scheme://host[:port][/subfolder]) with a bearer token.
func HTTP(rawURL, token string) (Remote, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return nil, fmt.Errorf("not a share URL: %q", rawURL)
	}
	prefix, err := tree.Clean(u.Path)
	if err != nil {
		return nil, err
	}
	return newClient(u.Scheme+"://"+u.Host, token, prefix), nil
}

type apiError struct {
	Status   int
	Code     string `json:"code"`
	Message  string `json:"error"`
	sentinel error
}

func (e *apiError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("remote: HTTP %d", e.Status)
	}
	return "remote: " + e.Message
}

func (e *apiError) Unwrap() error { return e.sentinel }

var sentinels = map[string]error{
	"precondition":    ErrPrecondition,
	"not_found":       ErrNotFound,
	"not_initialized": ErrNotInitialized,
	"unauthorized":    ErrUnauthorized,
	"forbidden":       ErrUnauthorized,
	"root_changed":    ErrDisconnected,
}

func (c *Client) url(endpoint string, q url.Values) string {
	return c.base + "/api/v1/" + endpoint + "?" + q.Encode()
}

func (c *Client) full(p string) string {
	if c.prefix == "" {
		return p
	}
	return strings.TrimSuffix(path.Join(c.prefix, p), "/")
}

func (c *Client) disconnected(err error) error {
	if c.dead != nil {
		select {
		case <-c.dead:
			if why := c.whyDead(); why != nil {
				return fmt.Errorf("%w: %w", ErrDisconnected, why)
			}
			return ErrDisconnected
		default:
		}
	}
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %v", ErrDisconnected, err)
}

func (c *Client) do(ctx context.Context, req *http.Request) (*http.Response, error) {
	if err := c.disconnected(nil); err != nil {
		return nil, err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.hc.Do(req.WithContext(ctx))
	if err != nil {
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		return nil, c.disconnected(err)
	}
	if resp.StatusCode < 300 || resp.StatusCode == http.StatusNotModified {
		return resp, nil
	}
	defer resp.Body.Close()
	e := &apiError{Status: resp.StatusCode}
	json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(e)
	e.sentinel = sentinels[e.Code]
	if e.sentinel == nil {
		switch resp.StatusCode {
		case 401, 403:
			e.sentinel = ErrUnauthorized
		case 404:
			e.sentinel = ErrNotFound
		case 409:
			e.sentinel = ErrPrecondition
		case 502, 503, 504:
			e.sentinel = ErrDisconnected // tailscale serve with nothing behind it, or a dead tunnel
		}
	}
	return nil, e
}

func (c *Client) getJSON(ctx context.Context, endpoint string, q url.Values, out any) error {
	req, _ := http.NewRequest(http.MethodGet, c.url(endpoint, q), nil)
	return c.roundTrip(ctx, req, out)
}

func (c *Client) post(ctx context.Context, endpoint string, q url.Values) error {
	req, _ := http.NewRequest(http.MethodPost, c.url(endpoint, q), nil)
	return c.roundTrip(ctx, req, nil)
}

func (c *Client) roundTrip(ctx context.Context, req *http.Request, out any) error {
	resp, err := c.do(ctx, req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		io.Copy(io.Discard, resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return c.disconnected(err)
	}
	return nil
}

func (c *Client) Ping(ctx context.Context) (Info, error) {
	var info Info
	err := c.getJSON(ctx, "ping", nil, &info)
	return info, err
}

func (c *Client) Init(ctx context.Context) (Info, error) {
	var info Info
	err := c.getJSON(ctx, "ping", url.Values{"init": {"1"}}, &info)
	return info, err
}

func (c *Client) Tree(ctx context.Context, etag string) (TreeResult, error) {
	req, _ := http.NewRequest(http.MethodGet, c.url("tree", nil), nil)
	if etag != "" {
		req.Header.Set("If-None-Match", `"`+etag+`"`)
	}
	resp, err := c.do(ctx, req)
	if err != nil {
		return TreeResult{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return TreeResult{ETag: etag, NotModified: true}, nil
	}
	var body struct {
		ETag    string       `json:"etag"`
		Entries []tree.Entry `json:"entries"`
		Opaque  []string     `json:"opaque"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return TreeResult{}, c.disconnected(err)
	}
	res := TreeResult{ETag: body.ETag, Entries: body.Entries, Opaque: body.Opaque}
	if c.prefix == "" {
		return res, nil
	}
	// Rooted at a subfolder of a share: a missing or unreadable subfolder must be
	// an error, never an empty tree that reads as "everything was deleted".
	found := false
	res.Entries, res.Opaque = nil, nil
	for _, e := range body.Entries {
		if e.Path == c.prefix {
			found = e.Kind == tree.Dir
		} else if rel, ok := c.rel(e.Path); ok {
			e.Path = rel
			res.Entries = append(res.Entries, e)
		}
	}
	for _, p := range body.Opaque {
		if rel, ok := c.rel(p); ok {
			res.Opaque = append(res.Opaque, rel)
		} else if strings.HasPrefix(c.prefix+"/", p+"/") {
			found = false
		}
	}
	if !found {
		return TreeResult{}, fmt.Errorf("%w: folder %q on the share is missing or unreadable", ErrNotFound, c.prefix)
	}
	return res, nil
}

func (c *Client) rel(p string) (string, bool) {
	r, ok := strings.CutPrefix(p, c.prefix+"/")
	return r, ok
}

func (c *Client) Hash(ctx context.Context, p string) (string, error) {
	var out struct {
		SHA256 string `json:"sha256"`
	}
	err := c.getJSON(ctx, "hash", url.Values{"path": {c.full(p)}}, &out)
	return out.SHA256, err
}

func (c *Client) Wait(ctx context.Context, etag string) (bool, error) {
	req, _ := http.NewRequest(http.MethodGet, c.url("wait", url.Values{"etag": {etag}, "timeout": {"25"}}), nil)
	resp, err := c.do(ctx, req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	io.Copy(io.Discard, resp.Body)
	return resp.StatusCode == http.StatusOK, nil
}

func (c *Client) List(ctx context.Context, dir string) ([]ListEntry, error) {
	var out struct {
		Entries []ListEntry `json:"entries"`
	}
	err := c.getJSON(ctx, "list", url.Values{"path": {c.full(dir)}}, &out)
	return out.Entries, err
}

func (c *Client) Mkdir(ctx context.Context, p string) error {
	return c.post(ctx, "mkdir", url.Values{"path": {c.full(p)}})
}

func (c *Client) Delete(ctx context.Context, p, cond string) error {
	return c.post(ctx, "delete", withCond(url.Values{"path": {c.full(p)}}, cond))
}

func (c *Client) Move(ctx context.Context, from, to, cond string) error {
	return c.post(ctx, "move", withCond(url.Values{"from": {c.full(from)}, "to": {c.full(to)}}, cond))
}

func withCond(q url.Values, cond string) url.Values {
	if cond != "" {
		q.Set("if", cond)
	}
	return q
}

func (c *Client) Download(ctx context.Context, p string, w io.Writer, progress func(n int64)) (tree.Entry, error) {
	ctx, watch := c.watchdog(ctx)
	defer watch.stop()
	req, _ := http.NewRequest(http.MethodGet, c.url("file", url.Values{"path": {c.full(p)}}), nil)
	resp, err := c.do(ctx, req)
	if err != nil {
		return tree.Entry{}, err
	}
	defer resp.Body.Close()
	mtime, _ := strconv.ParseInt(resp.Header.Get("X-Mtime"), 10, 64)
	want, sizeErr := strconv.ParseInt(resp.Header.Get("X-Size"), 10, 64)
	n, err := io.Copy(w, &progressReader{r: resp.Body, fn: progress, watch: watch})
	if err != nil {
		if ctx.Err() != nil {
			return tree.Entry{}, context.Cause(ctx)
		}
		var we *writeError
		if errors.As(err, &we) {
			return tree.Entry{}, we.err
		}
		return tree.Entry{}, c.disconnected(err)
	}
	if sizeErr == nil && n != want {
		return tree.Entry{}, fmt.Errorf("%w: got %d of %d bytes (file changed on the server while it was sent)", ErrPrecondition, n, want)
	}
	return tree.Entry{Path: p, Kind: tree.File, Size: n, Mtime: mtime}, nil
}

// Upload streams r (exactly size bytes) to path. The body is gzip-compressed
// when its first 64 KiB compress below 90%, the same rule the server uses.
func (c *Client) Upload(ctx context.Context, p string, mtime int64, r io.Reader, size int64, cond string, progress func(n int64)) (tree.Entry, error) {
	ctx, watch := c.watchdog(ctx)
	defer watch.stop()
	q := withCond(url.Values{
		"path":  {c.full(p)},
		"mtime": {strconv.FormatInt(mtime, 10)},
		"size":  {strconv.FormatInt(size, 10)},
	}, cond)
	src := &exactReader{r: r, left: size}
	br := bufio.NewReaderSize(&progressReader{r: src, fn: progress, watch: watch}, 64<<10)
	sample, _ := br.Peek(64 << 10)
	var body io.Reader = br
	compress := shrinks(sample)
	if compress {
		pr, pw := io.Pipe()
		go func() {
			gz, _ := gzip.NewWriterLevel(pw, gzip.BestSpeed)
			_, err := io.Copy(gz, br)
			if err == nil {
				err = gz.Close()
			}
			pw.CloseWithError(err)
		}()
		defer pr.Close()
		body = pr
	}
	req, _ := http.NewRequest(http.MethodPut, c.url("file", q), body)
	if compress {
		req.Header.Set("Content-Encoding", "gzip")
	} else {
		req.ContentLength = size
		if size == 0 {
			req.Body = http.NoBody
		}
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	var out tree.Entry
	err := c.roundTrip(ctx, req, &out)
	if err != nil {
		if src.err != nil {
			return tree.Entry{}, src.err
		}
		if ctx.Err() != nil {
			return tree.Entry{}, context.Cause(ctx)
		}
		return tree.Entry{}, err
	}
	out.Path = p
	return out, nil
}

func shrinks(sample []byte) bool {
	if len(sample) == 0 {
		return false
	}
	var buf bytes.Buffer
	zw, _ := zlib.NewWriterLevel(&buf, 1)
	zw.Write(sample)
	zw.Close()
	return buf.Len() < len(sample)*9/10
}

// ErrSourceChanged: the reader given to Upload did not yield exactly size bytes.
var ErrSourceChanged = errors.New("local file changed while it was uploaded")

type exactReader struct {
	r    io.Reader
	left int64
	err  error
}

func (e *exactReader) Read(p []byte) (int, error) {
	if e.left == 0 {
		// Probe for extra bytes: a grown file must not be committed with the old size.
		var one [1]byte
		n, err := e.r.Read(one[:])
		switch {
		case n > 0:
			e.err = ErrSourceChanged
		case err != nil && err != io.EOF:
			e.err = err
		default:
			return 0, io.EOF
		}
		return 0, e.err
	}
	if int64(len(p)) > e.left {
		p = p[:e.left]
	}
	n, err := e.r.Read(p)
	e.left -= int64(n)
	switch {
	case err == io.EOF && e.left > 0:
		e.err = ErrSourceChanged
	case err == io.EOF:
		return n, nil
	case err != nil:
		e.err = err
	}
	return n, e.err
}

type writeError struct{ err error }

func (w *writeError) Error() string { return w.err.Error() }

type progressReader struct {
	r     io.Reader
	fn    func(int64)
	watch *watchdog
}

func (p *progressReader) Read(b []byte) (int, error) {
	n, err := p.r.Read(b)
	if n > 0 {
		p.watch.alive()
		if p.fn != nil {
			p.fn(int64(n))
		}
	}
	return n, err
}

// WriteTo keeps io.Copy from hiding destination errors among transport errors.
func (p *progressReader) WriteTo(w io.Writer) (int64, error) {
	buf := make([]byte, 256<<10)
	var total int64
	for {
		n, rerr := p.Read(buf)
		if n > 0 {
			if _, err := w.Write(buf[:n]); err != nil {
				return total, &writeError{err}
			}
			total += int64(n)
		}
		if rerr == io.EOF {
			return total, nil
		}
		if rerr != nil {
			return total, rerr
		}
	}
}

// watchdog cancels a transfer that makes no progress for c.stall. TCP alone can
// take many minutes to notice a peer that vanished mid-transfer.
type watchdog struct {
	t *time.Timer
	d time.Duration
}

var errStalled = errors.New("transfer stalled")

func (c *Client) watchdog(ctx context.Context) (context.Context, *watchdog) {
	ctx, cancel := context.WithCancelCause(ctx)
	w := &watchdog{d: c.stall}
	w.t = time.AfterFunc(c.stall, func() { cancel(fmt.Errorf("%w: %w (no data for %s)", ErrDisconnected, errStalled, c.stall)) })
	return ctx, w
}

func (w *watchdog) alive() { w.t.Reset(w.d) }
func (w *watchdog) stop()  { w.t.Stop() }

// SpeedDown downloads n incompressible bytes and reports how long it took.
func (c *Client) SpeedDown(ctx context.Context, n int64) (time.Duration, error) {
	req, _ := http.NewRequest(http.MethodGet, c.url("speedtest", url.Values{"bytes": {strconv.FormatInt(n, 10)}}), nil)
	req.Header.Set("Accept-Encoding", "identity")
	start := time.Now()
	resp, err := c.do(ctx, req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	got, err := io.Copy(io.Discard, resp.Body)
	if err == nil && got != n {
		err = fmt.Errorf("speedtest: got %d of %d bytes", got, n)
	}
	return time.Since(start), err
}

// SpeedUp uploads n incompressible bytes and reports how long it took.
func (c *Client) SpeedUp(ctx context.Context, n int64) (time.Duration, error) {
	req, _ := http.NewRequest(http.MethodPut, c.url("speedtest", nil), io.LimitReader(rand.Reader, n))
	req.ContentLength = n
	start := time.Now()
	err := c.roundTrip(ctx, req, nil)
	return time.Since(start), err
}

func (c *Client) Close() error {
	var err error
	c.once.Do(func() {
		c.hc.CloseIdleConnections()
		if c.onClose != nil {
			err = c.onClose()
		}
	})
	return err
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}
