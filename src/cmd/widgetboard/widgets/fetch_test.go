package widgets

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const secretValue = "S3cr3t-Key-123"

// proxyEnv has a widget "alice.weather" granted example.com (the name in httptest's certificate) and
// an HTTPS upstream; connections to example.com:443 are redirected to the upstream.
type proxyEnv struct {
	*env
	srv  *httptest.Server
	hits atomic.Int32
	api  *httptest.Server
}

func newProxyEnv(t *testing.T) *proxyEnv {
	t.Helper()
	e := newEnv(t)
	p := &proxyEnv{env: e}
	p.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.hits.Add(1)
		switch r.URL.Path {
		case "/redir":
			http.Redirect(w, r, "https://example.com/echo?from=redirect", http.StatusFound)
		case "/redir-away":
			http.Redirect(w, r, "https://other.example.net/echo", http.StatusFound)
		case "/loop":
			http.Redirect(w, r, "https://example.com/loop", http.StatusFound)
		case "/big":
			w.Write(bytes.Repeat([]byte("x"), maxFetchResponse+10))
		case "/slow":
			time.Sleep(300 * time.Millisecond)
		default: // /echo: reflects what it received
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Set-Cookie", "tracker=1")
			w.Header().Set("X-Debug-Key", r.Header.Get("X-Api-Key"))
			json.NewEncoder(w).Encode(map[string]any{
				"query": r.URL.RawQuery, "apiKey": r.Header.Get("X-Api-Key"), "auth": r.Header.Get("Authorization"),
				"ua": r.Header.Get("User-Agent"), "body": string(body), "method": r.Method, "cookie": r.Header.Get("Cookie"),
			})
		}
	}))
	t.Cleanup(p.srv.Close)

	pool := x509.NewCertPool()
	pool.AddCert(p.srv.Certificate())
	px := e.m.proxy
	px.tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	_, port, _ := net.SplitHostPort(p.srv.Listener.Addr().String())
	px.dialPort = port
	px.rewrite = func(addr string) string { return p.srv.Listener.Addr().String() }
	px.blockIP = func(ip netip.Addr) bool { return !ip.IsLoopback() } // the test upstream is on loopback
	e.m.now = func() time.Time { return fixedNow }

	e.host.publish("alice.weather", "1.0.0", manifestDoc("alice.weather", "1.0.0", network("example.com"), withSecret("apiKey")), nil)
	e.mustInstall("alice.weather", "", "example.com")
	if err := e.m.secrets.Set("alice.weather", "apiKey", secretValue); err != nil {
		t.Fatal(err)
	}

	mux := http.NewServeMux()
	e.m.Register(mux, nil2auth())
	p.api = httptest.NewServer(mux)
	t.Cleanup(p.api.Close)
	return p
}

func (p *proxyEnv) call(t *testing.T, id string, req any, hdr ...string) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(req)
	r, _ := http.NewRequest("POST", p.api.URL+"/api/widgets/"+id+"/fetch", bytes.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (p *proxyEnv) fetch(t *testing.T, req fetchRequest) (int, map[string]any) {
	return p.call(t, "alice.weather", req)
}

func echoBody(t *testing.T, out map[string]any) map[string]any {
	t.Helper()
	var echo map[string]any
	if err := json.Unmarshal([]byte(out["body"].(string)), &echo); err != nil {
		t.Fatalf("body is not the echo: %v (%v)", err, out)
	}
	return echo
}

func TestFetchBasics(t *testing.T) {
	p := newProxyEnv(t)
	status, out := p.fetch(t, fetchRequest{URL: "https://example.com/echo?city=Pittsburgh"})
	if status != 200 || out["ok"] != true || out["status"] != float64(200) {
		t.Fatalf("%d %v", status, out)
	}
	echo := echoBody(t, out)
	if echo["query"] != "city=Pittsburgh" || echo["ua"] != "WidgetBoard/1.2.0 (alice.weather)" || echo["method"] != "GET" {
		t.Errorf("%v", echo)
	}
	hdrs := out["headers"].(map[string]any)
	if hdrs["content-type"] != "application/json" {
		t.Errorf("headers: %v", hdrs)
	}
	if _, has := hdrs["set-cookie"]; has {
		t.Error("Set-Cookie must not be passed to the widget")
	}
	if _, has := hdrs["x-debug-key"]; has {
		t.Error("unlisted response headers must not be passed")
	}

	status, out = p.fetch(t, fetchRequest{URL: "https://example.com/echo", Method: "post", Body: `{"a":1}`, Headers: map[string]string{"Content-Type": "application/json"}})
	if e := echoBody(t, out); status != 200 || e["method"] != "POST" || e["body"] != `{"a":1}` {
		t.Errorf("POST: %v", e)
	}
	// an upstream error is still a successful proxy call; the widget sees ok:false
	if status, out = p.fetch(t, fetchRequest{URL: "https://example.com/nothing-here-404"}); status != 200 {
		t.Errorf("proxy status: %d", status)
	}
}

func TestFetchSecrets(t *testing.T) {
	p := newProxyEnv(t)
	// in the URL (percent-encoded), in a header, in Authorization, and in the body
	status, out := p.fetch(t, fetchRequest{
		URL:     "https://example.com/echo?key={{secret:apiKey}}",
		Method:  "POST",
		Body:    "token={{secret:apiKey}}",
		Headers: map[string]string{"X-Api-Key": "{{secret:apiKey}}", "Authorization": "Bearer {{secret:apiKey}}"},
	})
	if status != 200 {
		t.Fatalf("%d %v", status, out)
	}
	raw, _ := json.Marshal(out)
	if strings.Contains(string(raw), secretValue) {
		t.Fatalf("the secret came back to the widget: %s", raw)
	}
	echo := echoBody(t, out)
	for k, v := range echo {
		if k == "ua" || k == "method" || k == "cookie" {
			continue
		}
		if !strings.Contains(fmt.Sprint(v), "[redacted]") {
			t.Errorf("%s: the upstream received the secret, and the echo should be scrubbed: %v", k, v)
		}
	}
	if !strings.Contains(out["headers"].(map[string]any)["content-type"].(string), "json") {
		t.Error("headers lost")
	}

	for name, req := range map[string]fetchRequest{
		"unset secret":          {URL: "https://example.com/echo?k={{secret:other}}"},
		"undeclared key":        {URL: "https://example.com/echo", Headers: map[string]string{"X-Api-Key": "{{secret:missing}}"}},
		"literal Authorization": {URL: "https://example.com/echo", Headers: map[string]string{"Authorization": "Bearer abc"}},
	} {
		if status, _ := p.fetch(t, req); status != 400 {
			t.Errorf("%s: %d", name, status)
		}
	}
	// another widget's secret cannot be named
	p.host.publish("bob.other", "1.0.0", manifestDoc("bob.other", "1.0.0", network("example.com")), nil)
	p.mustInstall("bob.other", "", "example.com")
	if status, _ := p.call(t, "bob.other", fetchRequest{URL: "https://example.com/echo?k={{secret:apiKey}}"}); status != 400 {
		t.Errorf("a widget used a secret it did not declare: %d", status)
	}
}

func TestFetchRefusals(t *testing.T) {
	p := newProxyEnv(t)
	cases := map[string]struct {
		req  fetchRequest
		want int
	}{
		"host not granted": {fetchRequest{URL: "https://evil.example.org/"}, 403},
		"plain http":       {fetchRequest{URL: "http://example.com/echo"}, 403},
		"other port":       {fetchRequest{URL: "https://example.com:8443/echo"}, 403},
		"userinfo":         {fetchRequest{URL: "https://user:pw@example.com/echo"}, 403},
		"look-alike host":  {fetchRequest{URL: "https://example.com.evil.org/"}, 403},
		"subdomain":        {fetchRequest{URL: "https://api.example.com/"}, 403},
		"IP literal":       {fetchRequest{URL: "https://127.0.0.1/echo"}, 403},
		"loopback name":    {fetchRequest{URL: "https://localhost/echo"}, 403},
		"file scheme":      {fetchRequest{URL: "file:///etc/passwd"}, 400},
		"no URL":           {fetchRequest{}, 400},
		"relative URL":     {fetchRequest{URL: "/echo"}, 400},
		"DELETE":           {fetchRequest{URL: "https://example.com/echo", Method: "DELETE"}, 400},
		"GET with body":    {fetchRequest{URL: "https://example.com/echo", Body: "x"}, 400},
		"Cookie header":    {fetchRequest{URL: "https://example.com/echo", Headers: map[string]string{"Cookie": "a=b"}}, 400},
		"Host header":      {fetchRequest{URL: "https://example.com/echo", Headers: map[string]string{"Host": "evil"}}, 400},
		"header injection": {fetchRequest{URL: "https://example.com/echo", Headers: map[string]string{"Accept": "a\r\nX: y"}}, 400},
		"huge body":        {fetchRequest{URL: "https://example.com/echo", Method: "POST", Body: strings.Repeat("x", maxFetchBody+1)}, 400},
		"long URL":         {fetchRequest{URL: "https://example.com/" + strings.Repeat("a", 3000)}, 400},
	}
	before := p.hits.Load()
	for name, c := range cases {
		if status, out := p.fetch(t, c.req); status != c.want {
			t.Errorf("%s: got %d want %d (%v)", name, status, c.want, out)
		}
	}
	if p.hits.Load() != before {
		t.Error("a refused request reached the upstream")
	}

	if status, _ := p.call(t, "nobody.nothing", fetchRequest{URL: "https://example.com/"}); status != 404 {
		t.Errorf("unknown widget: %d", status)
	}
	p.m.SetEnabled("alice.weather", false)
	if status, _ := p.fetch(t, fetchRequest{URL: "https://example.com/echo"}); status != 404 {
		t.Errorf("disabled widget: %d", status)
	}
}

func TestFetchOriginChecks(t *testing.T) {
	p := newProxyEnv(t)
	req := fetchRequest{URL: "https://example.com/echo"}
	for name, hdr := range map[string][]string{
		"Origin null":     {"Origin", "null"},
		"another site":    {"Origin", "http://evil.example"},
		"Sec-Fetch cross": {"Sec-Fetch-Site", "cross-site"},
	} {
		if status, _ := p.call(t, "alice.weather", req, hdr...); status != 403 {
			t.Errorf("%s: %d", name, status)
		}
	}
	if status, _ := p.call(t, "alice.weather", req, "Origin", p.api.URL); status != 200 {
		t.Errorf("same-origin: %d", status)
	}
}

func TestFetchRedirectsAndLimits(t *testing.T) {
	p := newProxyEnv(t)
	if status, out := p.fetch(t, fetchRequest{URL: "https://example.com/redir"}); status != 200 || echoBody(t, out)["query"] != "from=redirect" {
		t.Errorf("a redirect to a granted host should be followed: %d %v", status, out)
	}
	if status, _ := p.fetch(t, fetchRequest{URL: "https://example.com/redir-away"}); status != 502 {
		t.Errorf("a redirect to a host that is not granted must fail: %d", status)
	}
	if status, _ := p.fetch(t, fetchRequest{URL: "https://example.com/loop"}); status != 502 {
		t.Errorf("redirect loop: %d", status)
	}
	if status, out := p.fetch(t, fetchRequest{URL: "https://example.com/big"}); status != 502 || !strings.Contains(fmt.Sprint(out["error"]), "1 MiB") {
		t.Errorf("oversize response: %d %v", status, out)
	}
}

func TestFetchTimeout(t *testing.T) {
	p := newProxyEnv(t)
	p.m.proxy.timeout = 100 * time.Millisecond
	if status, _ := p.fetch(t, fetchRequest{URL: "https://example.com/slow"}); status != 504 {
		t.Errorf("a slow upstream should time out with 504, got %d", status)
	}
}

func TestFetchRateLimit(t *testing.T) {
	p := newProxyEnv(t)
	// the clock is frozen, so the bucket never refills
	var limited int
	for i := 0; i < int(rateBurst)+5; i++ {
		status, _ := p.fetch(t, fetchRequest{URL: "https://example.com/echo"})
		if status == 429 {
			limited++
		}
	}
	if limited != 5 {
		t.Errorf("expected 5 rate-limited calls, got %d", limited)
	}
	// limits are per widget
	p.host.publish("bob.other", "1.0.0", manifestDoc("bob.other", "1.0.0", network("example.com")), nil)
	p.mustInstall("bob.other", "", "example.com")
	if status, _ := p.call(t, "bob.other", fetchRequest{URL: "https://example.com/echo"}); status != 200 {
		t.Errorf("another widget was limited: %d", status)
	}
}

// The production address rules, exercised through a real connection attempt: the test upstream is on
// loopback and the default blockIP must refuse it even though the host name is granted.
func TestFetchRefusesInternalAddresses(t *testing.T) {
	p := newProxyEnv(t)
	p.m.proxy.blockIP = blockedIP
	before := p.hits.Load()
	status, out := p.fetch(t, fetchRequest{URL: "https://example.com/echo"})
	if status != 502 {
		t.Fatalf("a granted name resolving to loopback must be refused: %d %v", status, out)
	}
	if p.hits.Load() != before {
		t.Error("the connection reached the upstream")
	}
	// and a different port is refused even for a public address
	p.m.proxy.blockIP = func(netip.Addr) bool { return false }
	p.m.proxy.dialPort = "443"
	if status, _ := p.fetch(t, fetchRequest{URL: "https://example.com/echo"}); status != 502 {
		t.Errorf("dialling the wrong port: %d", status)
	}
}

func TestBlockedIP(t *testing.T) {
	for _, s := range []string{
		"127.0.0.1", "127.1.2.3", "10.0.0.5", "172.16.0.1", "172.31.255.255", "192.168.1.1", "169.254.169.254", "0.0.0.0",
		"100.64.0.1", "224.0.0.1", "255.255.255.255", "198.18.0.1", "240.0.0.1", "::1", "::", "fe80::1", "fc00::1", "fd12::1",
		"::ffff:127.0.0.1", "::ffff:10.0.0.1", "::ffff:192.168.0.1", "64:ff9b::7f00:1", "2002:7f00:1::1", "ff02::1",
	} {
		if !blockedIP(netip.MustParseAddr(s)) {
			t.Errorf("%s must be blocked", s)
		}
	}
	for _, s := range []string{"8.8.8.8", "1.1.1.1", "93.184.216.34", "2606:4700:4700::1111", "172.32.0.1"} {
		if blockedIP(netip.MustParseAddr(s)) {
			t.Errorf("%s must be allowed", s)
		}
	}
	// the host's own addresses are blocked whatever they are
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if pfx, err := netip.ParsePrefix(a.String()); err == nil && !blockedIP(pfx.Addr()) {
			t.Errorf("own address %s is not blocked", pfx.Addr())
		}
	}
}

func TestScrubberPrefersLongerSecrets(t *testing.T) {
	s := scrubber([]string{"abc", "abcdef", "a b"})
	if got := s("x abcdef y abc z a%20b a+b"); strings.Contains(got, "def") || strings.Contains(got, "abc") {
		t.Errorf("%q", got)
	}
}
