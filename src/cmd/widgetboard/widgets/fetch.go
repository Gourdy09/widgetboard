package widgets

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"

	"widgetboard/cmd/widgetboard/auth"
)

// ctx.http.fetch for installed widgets (spec section 9). Widgets in a sandboxed frame cannot use the
// network at all, so the host makes the request on their behalf under these rules:
//
//   - only https, port 443, and only hosts in the widget's granted permissions.network
//   - at most 3 redirects, each to a granted host
//   - the connection must not go to a loopback, private, link-local or otherwise internal address,
//     checked on the resolved address at connect time (so DNS tricks and redirects cannot get around it)
//   - GET and POST, 64 KiB request body, 1 MiB response, 10 s, a per-widget rate limit
//   - only a short list of request headers; the host sets User-Agent
//   - {{secret:key}} placeholders are expanded here, and the exact secret values are scrubbed from
//     what is returned
const (
	maxFetchBody     = 64 << 10
	maxFetchResponse = 1 << 20
	fetchTimeout     = 10 * time.Second
	maxRedirects     = 3
	rateBurst        = 20.0
	ratePerSecond    = 1.0
)

var (
	rePlaceholder = regexp.MustCompile(`\{\{secret:([a-zA-Z0-9]{1,32})\}\}`)

	allowedRequestHeaders = map[string]bool{
		"Accept": true, "Accept-Language": true, "Content-Type": true,
		"If-None-Match": true, "If-Modified-Since": true, "X-Api-Key": true, "Authorization": true,
	}
	passedResponseHeaders = []string{"Content-Type", "Etag", "Last-Modified", "Cache-Control", "Retry-After"}

	blockedPrefixes = mustPrefixes(
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15", "198.51.100.0/24",
		"203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48", "2001::/32", "2001:db8::/32",
		"2002::/16", "fec0::/10",
	)
)

func mustPrefixes(list ...string) []netip.Prefix {
	out := make([]netip.Prefix, len(list))
	for i, s := range list {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

// blockedIP reports whether a widget must never be able to connect to ip.
func blockedIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return true
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return true
		}
	}
	addrs, _ := net.InterfaceAddrs() // the host's own addresses, whatever they are
	for _, a := range addrs {
		if p, err := netip.ParsePrefix(a.String()); err == nil && p.Addr().Unmap() == ip {
			return true
		}
	}
	return false
}

type bucket struct {
	tokens float64
	last   time.Time
}

type fetchProxy struct {
	m        *Manager
	tr       *http.Transport
	blockIP  func(netip.Addr) bool
	dialPort string // the port connections may use; always 443 outside tests
	timeout  time.Duration
	rewrite  func(addr string) string // tests only: where to actually connect

	mu      sync.Mutex
	buckets map[string]*bucket
}

func newFetchProxy(m *Manager) *fetchProxy {
	p := &fetchProxy{m: m, blockIP: blockedIP, dialPort: "443", timeout: fetchTimeout, buckets: map[string]*bucket{}}
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: p.control}
	p.tr = &http.Transport{
		Proxy: nil, // never an environment proxy: the address check must see the real peer
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if p.rewrite != nil {
				addr = p.rewrite(addr)
			}
			return dialer.DialContext(ctx, network, addr)
		},
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 8 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	return p
}

// control runs after DNS resolution, once per connection attempt, on the exact address being dialled.
func (p *fetchProxy) control(network, address string, _ syscall.RawConn) error {
	host, port, err := net.SplitHostPort(address)
	if err != nil || port != p.dialPort {
		return errors.New("port not allowed")
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || p.blockIP(ip) {
		return errors.New("address not allowed")
	}
	return nil
}

func (p *fetchProxy) allow(id string) (bool, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.m.now()
	b := p.buckets[id]
	if b == nil {
		b = &bucket{tokens: rateBurst, last: now}
		p.buckets[id] = b
	}
	b.tokens += now.Sub(b.last).Seconds() * ratePerSecond
	if b.tokens > rateBurst {
		b.tokens = rateBurst
	}
	b.last = now
	if b.tokens < 1 {
		return false, time.Duration((1 - b.tokens) / ratePerSecond * float64(time.Second))
	}
	b.tokens--
	return true, 0
}

// checkURL enforces scheme, userinfo, port and the host allow-list.
func checkURL(u *url.URL, allowed []string) error {
	if u.Scheme != "https" {
		return errors.New("only https URLs are allowed")
	}
	if u.User != nil {
		return errors.New("URLs with credentials are not allowed")
	}
	if port := u.Port(); port != "" && port != "443" {
		return errors.New("only port 443 is allowed")
	}
	if !contains(allowed, strings.ToLower(u.Hostname())) {
		return errors.New("host is not in this widget's permissions")
	}
	return nil
}

type fetchRequest struct {
	URL     string            `json:"url"`
	Method  string            `json:"method"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

type fetchResponse struct {
	OK      bool              `json:"ok"`
	Status  int               `json:"status"`
	Headers map[string]string `json:"headers"`
	Body    string            `json:"body"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(v)
}

func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

// fetchHandler backs ctx.http.fetch: POST /api/widgets/{id}/fetch. It is public (anonymous dashboard
// viewers use it) and is safe only because of the rules at the top of this file.
func (m *Manager) fetchHandler(w http.ResponseWriter, r *http.Request) {
	if !auth.SameOrigin(r) {
		jsonError(w, http.StatusForbidden, "cross-origin request refused")
		return
	}
	id := r.PathValue("id")
	mf, granted, ok := m.active(id)
	if !ok {
		jsonError(w, http.StatusNotFound, "widget is not available")
		return
	}
	if ok, wait := m.proxy.allow(id); !ok {
		w.Header().Set("Retry-After", fmt.Sprint(int(wait.Seconds())+1))
		jsonError(w, http.StatusTooManyRequests, "rate limit reached for this widget")
		return
	}
	var req fetchRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxFetchBody)).Decode(&req); err != nil {
		jsonError(w, http.StatusBadRequest, "bad request")
		return
	}
	resp, status, err := m.proxy.do(r.Context(), id, mf, granted, req, m.secrets)
	if err != nil {
		jsonError(w, status, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

type secretLookup interface {
	Get(id, key string) (string, bool)
	All(id string) []string
}

func (p *fetchProxy) do(ctx context.Context, id string, mf *Manifest, granted []string, req fetchRequest, secrets secretLookup) (*fetchResponse, int, error) {
	bad := func(format string, a ...any) (*fetchResponse, int, error) {
		return nil, http.StatusBadRequest, fmt.Errorf(format, a...)
	}
	method := strings.ToUpper(req.Method)
	if method == "" {
		method = http.MethodGet
	}
	if method != http.MethodGet && method != http.MethodPost {
		return bad("only GET and POST are allowed")
	}
	if method == http.MethodGet && req.Body != "" {
		return bad("a GET request cannot have a body")
	}

	var subErr error
	expand := func(s string, escape bool) string {
		return rePlaceholder.ReplaceAllStringFunc(s, func(ph string) string {
			key := rePlaceholder.FindStringSubmatch(ph)[1]
			if !mf.SecretKeys[key] {
				subErr = fmt.Errorf("%q is not a secret setting of this widget", key)
				return ""
			}
			v, set := secrets.Get(id, key)
			if !set {
				subErr = fmt.Errorf("secret %q has not been set", key)
				return ""
			}
			if escape {
				return url.QueryEscape(v)
			}
			return v
		})
	}

	rawURL := expand(req.URL, true)
	if len(rawURL) > 2048 {
		return bad("URL is too long")
	}
	hdrs := http.Header{}
	if len(req.Headers) > 10 {
		return bad("too many headers")
	}
	for k, v := range req.Headers {
		name := http.CanonicalHeaderKey(k)
		if !allowedRequestHeaders[name] {
			return bad("header %q is not allowed", k)
		}
		if name == "Authorization" && !rePlaceholder.MatchString(v) {
			return bad("Authorization must come from a {{secret:key}} setting")
		}
		val := expand(v, false)
		if len(val) > 4096 || strings.ContainsAny(val, "\r\n\x00") {
			return bad("header %q has an invalid value", k)
		}
		hdrs.Set(name, val)
	}
	body := expand(req.Body, false)
	if subErr != nil {
		return bad("%v", subErr)
	}
	if len(body) > maxFetchBody {
		return bad("request body is larger than %d bytes", maxFetchBody)
	}

	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return bad("invalid URL")
	}
	if err := checkURL(u, granted); err != nil {
		return nil, http.StatusForbidden, err
	}

	var bodyReader io.Reader
	if method == http.MethodPost {
		bodyReader = strings.NewReader(body)
	}
	hr, err := http.NewRequestWithContext(ctx, method, u.String(), bodyReader)
	if err != nil {
		return bad("invalid request")
	}
	hr.Header = hdrs
	hr.Header.Set("User-Agent", fmt.Sprintf("WidgetBoard/%s (%s)", p.m.cfg.HostVersion, id))

	client := &http.Client{
		Transport: p.tr,
		Timeout:   p.timeout,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) > maxRedirects {
				return errors.New("too many redirects")
			}
			return checkURL(next.URL, granted)
		},
	}
	resp, err := client.Do(hr)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) && errors.Is(ue.Err, context.DeadlineExceeded) {
			return nil, http.StatusGatewayTimeout, errors.New("the request timed out")
		}
		return nil, http.StatusBadGateway, errors.New("the request failed")
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxFetchResponse+1))
	if err != nil {
		return nil, http.StatusBadGateway, errors.New("the response could not be read")
	}
	if len(data) > maxFetchResponse {
		return nil, http.StatusBadGateway, errors.New("the response is larger than 1 MiB")
	}

	scrub := scrubber(secrets.All(id))
	out := &fetchResponse{OK: resp.StatusCode >= 200 && resp.StatusCode < 300, Status: resp.StatusCode,
		Headers: map[string]string{}, Body: scrub(string(data))}
	for _, name := range passedResponseHeaders {
		if v := resp.Header.Get(name); v != "" {
			out.Headers[strings.ToLower(name)] = scrub(v)
		}
	}
	for name, vals := range resp.Header {
		if strings.HasPrefix(strings.ToLower(name), "x-ratelimit-") && len(vals) > 0 {
			out.Headers[strings.ToLower(name)] = scrub(vals[0])
		}
	}
	return out, http.StatusOK, nil
}

// scrubber replaces every exact occurrence of a secret value (raw and URL-escaped) with [redacted],
// so an upstream that echoes its input cannot hand the secret back to the widget.
func scrubber(values []string) func(string) string {
	var pairs []string
	values = append([]string(nil), values...)
	sort.Slice(values, func(i, j int) bool { return len(values[i]) > len(values[j]) }) // longest first
	for _, v := range values {
		pairs = append(pairs, v, "[redacted]")
		if e := url.QueryEscape(v); e != v {
			pairs = append(pairs, e, "[redacted]")
		}
	}
	if len(pairs) == 0 {
		return func(s string) string { return s }
	}
	r := strings.NewReplacer(pairs...)
	return r.Replace
}
