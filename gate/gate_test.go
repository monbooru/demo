package main

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeCopies struct {
	dir   string
	body  string
	mu    sync.Mutex
	srv   map[int]*http.Server
	stops int
}

func (f *fakeCopies) path(n int) string { return filepath.Join(f.dir, fmt.Sprintf("%02d.sock", n)) }

func (f *fakeCopies) start(n int) error {
	_ = os.Remove(f.path(n))
	l, err := net.Listen("unix", f.path(n))
	if err != nil {
		return err
	}
	s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			return
		}
		w.Header().Set("Set-Cookie", "x=1; Domain=monbooru.com")
		w.Header().Set("Service-Worker-Allowed", "/")
		fmt.Fprintf(w, "copy %d host=%s cookie=%s ip=%s fwd=%s proto=%s %s", n, r.Host, r.Header.Get("Cookie"), r.Header.Get("X-Real-Ip"), r.Header.Get("X-Forwarded-For"), r.Header.Get("X-Forwarded-Proto"), f.body)
	})}
	go s.Serve(l)
	f.mu.Lock()
	f.srv[n] = s
	f.mu.Unlock()
	return nil
}

func (f *fakeCopies) stop(n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stops++
	if s := f.srv[n]; s != nil {
		s.Close()
		delete(f.srv, n)
	}
	_ = os.Remove(f.path(n))
	return nil
}

func (f *fakeCopies) stopCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stops
}

func (f *fakeCopies) dial(n int) (net.Conn, error) { return dialSocket(f.path(n)) }

func testGate(t *testing.T, slots int, tweak func(*config)) (*gate, *fakeCopies) {
	t.Helper()
	c, err := parseConfig([]string{"-slots", fmt.Sprint(slots), "-closed-file", filepath.Join(t.TempDir(), "closed"), "-version-file", filepath.Join(t.TempDir(), "none"), "-start-wait", "3s"})
	if err != nil {
		t.Fatal(err)
	}
	if tweak != nil {
		tweak(c)
	}
	f := &fakeCopies{dir: t.TempDir(), srv: map[int]*http.Server{}}
	g := newGate(c, f)
	t.Cleanup(func() {
		for i := 1; i <= slots; i++ {
			f.stop(i)
		}
	})
	return g, f
}

func do(g *gate, method, host, path string, h map[string]string, cookie string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "https://"+host+path, nil)
	r.Host = host
	for k, v := range h {
		r.Header.Set(k, v)
	}
	if cookie != "" {
		r.Header.Set("Cookie", cookie)
	}
	w := httptest.NewRecorder()
	g.ServeHTTP(w, r)
	return w
}

func startFrom(t *testing.T, g *gate, ip, cookie string) (string, *httptest.ResponseRecorder) {
	t.Helper()
	w := do(g, "POST", "demo.monbooru.com", "/start", map[string]string{"Origin": "https://demo.monbooru.com", "X-Real-Ip": ip}, cookie)
	for _, c := range w.Result().Cookies() {
		if c.Name == "__Host-demo" {
			if !c.Secure || !c.HttpOnly || c.Path != "/" || c.Domain != "" {
				t.Fatalf("cookie flags: %+v", c)
			}
			return c.Name + "=" + c.Value, w
		}
	}
	return "", w
}

func TestPolicy(t *testing.T) {
	cases := []struct {
		method, path, ctype string
		want                verdict
	}{
		{"GET", "/", "", pass},
		{"GET", "/images/12", "", pass},
		{"POST", "/images/12/tags", "application/x-www-form-urlencoded", pass},
		{"DELETE", "/images/12", "", pass},
		{"GET", "/internal/tags/suggest", "", pass},
		{"GET", "/tags/5/rules", "", pass},
		{"GET", "/internal/monloader-status", "", pass},
		{"POST", "/internal/monloader/disconnect", "", refuse},
		{"GET", "/internal/plugin/relay", "", refuse},
		{"GET", "/internal/desktop-power", "", refuse},
		{"GET", "/internal/browse", "", refuse},
		{"GET", "/settings/themes/dark/preview", "", pass},
		{"POST", "/settings/themes/dark/preview", "", refuse},
		{"GET", "/settings/themes/dark/export", "", refuse},
		{"POST", "/images/+12/autotag", "", refuse},
		{"POST", "/images/+12/transfer", "", refuse},
		{"POST", "/tags/+5/local", "", refuse},
		{"POST", "/internal/open-folder", "", refuse},
		{"GET", "/settings", "", pass},
		{"POST", "/settings", "", refuse},
		{"GET", "/settings/galleries/default/export", "", refuse},
		{"POST", "/settings/auth/password", "", refuse},
		{"GET", "/api/v1/images/search", "", refuse},
		{"GET", "/booru/x/posts.json", "", refuse},
		{"POST", "/upload", "", refuse},
		{"POST", "/images/12/tags", "multipart/form-data; boundary=x", refuse},
		{"POST", "/internal/batch-download", "", refuse},
		{"POST", "/internal/batch-download/count", "", refuse},
		{"POST", "/internal/gallery/switch", "", refuse},
		{"GET", "/i/abc", "", refuse},
		{"POST", "/images/12/autotag", "", refuse},
		{"POST", "/images/12/transfer", "", refuse},
		{"GET", "/internal/plugins/pairing", "", quiet},
		{"POST", "/images/12/lookup", "", offline},
		{"POST", "/images/12/sources/fetch", "", offline},
		{"POST", "/images/12/replace", "", offline},
		{"POST", "/tags/4/ptr-lookup", "", offline},
		{"POST", "/internal/batch-lookup", "", offline},
		{"GET", "/tags/4/ptr-lookup-dialog", "", pass},
		{"PUT", "/api/v1/install/plugins/x", "", refuse},
		{"OPTIONS", "/", "", refuse},
	}
	for _, c := range cases {
		r := httptest.NewRequest(c.method, "https://demo.monbooru.com"+c.path, nil)
		if c.ctype != "" {
			r.Header.Set("Content-Type", c.ctype)
		}
		if got := judge(r); got != c.want {
			t.Errorf("%s %s (%s): got %d, want %d", c.method, c.path, c.ctype, got, c.want)
		}
	}
}

func TestCanonical(t *testing.T) {
	for p, want := range map[string]bool{
		"/images/12":                          true,
		"/?q=a%2Fb":                           true,
		"/relations/../settings/auth":         false,
		"//settings/x":                        false,
		"/static/%2e%2e/api/v1/images/search": false,
		"/images/73%2ftags":                   false,
		"/a/./b":                              false,
		"/a/..":                               false,
	} {
		u, err := url.ParseRequestURI(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := canonical(&http.Request{URL: u}); got != want {
			t.Errorf("%s: got %v", p, got)
		}
	}
}

func TestClient(t *testing.T) {
	r := httptest.NewRequest("POST", "/start", nil)
	if _, _, ok := client(r); ok {
		t.Fatal("no address accepted")
	}
	r.Header.Add("X-Real-Ip", "1.2.3.4")
	r.Header.Add("X-Real-Ip", "5.6.7.8")
	if _, _, ok := client(r); ok {
		t.Fatal("two addresses accepted")
	}
	r.Header.Set("X-Real-Ip", "2001:db8:1:2:3::9")
	a, w, ok := client(r)
	if !ok || a != "2001:db8:1:2::/64" || w != "2001:db8:1::/48" {
		t.Fatalf("got %s %s %v", a, w, ok)
	}
	r.Header.Set("X-Real-Ip", "::ffff:10.1.2.3")
	if a, w, _ := client(r); a != "10.1.2.3/32" || w != "10.1.2.0/24" {
		t.Fatalf("got %s %s", a, w)
	}
}

func TestStartAndProxy(t *testing.T) {
	g, _ := testGate(t, 3, nil)
	ck, w := startFrom(t, g, "10.0.0.1", "")
	if w.Code != http.StatusSeeOther || ck == "" {
		t.Fatalf("start: %d %s", w.Code, w.Body)
	}
	w = do(g, "GET", "demo.monbooru.com", "/images/1", map[string]string{"X-Real-Ip": "10.0.0.1", "X-Forwarded-For": "9.9.9.9"}, ck+"; pref=1")
	b := w.Body.String()
	if !strings.Contains(b, "copy 1 host=demo.monbooru.com cookie=pref=1 ip= fwd= proto=https") {
		t.Fatalf("proxied request: %s", b)
	}
	if w := do(g, "GET", "demo.monbooru.com", "/", nil, ""); !isStartPage(w) {
		t.Fatalf("no cookie: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(g, "GET", "demo.monbooru.com", "/tags", nil, ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("no cookie on a deep link: %d %s", w.Code, w.Header().Get("Location"))
	}
	if w := do(g, "GET", "demo.monbooru.com", "/tags", map[string]string{"Hx-Request": "true"}, ""); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), msgRefused) {
		t.Fatalf("htmx without a copy: %d", w.Code)
	}
	if w := do(g, "GET", "demo.monbooru.com", "/settings/auth", nil, ck); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), msgRefused) {
		t.Fatalf("refused: %d", w.Code)
	}
	if w := do(g, "POST", "demo.monbooru.com", "/images/1/lookup", nil, ck); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), msgOffline) {
		t.Fatalf("offline: %d", w.Code)
	}
	if w := do(g, "GET", "demo.monbooru.com", "/internal/plugins/pairing", nil, ck); w.Code != http.StatusNoContent {
		t.Fatalf("quiet: %d", w.Code)
	}
	if w := do(g, "GET", "demo.monbooru.com", "/a/../settings", nil, ck); w.Code != http.StatusBadRequest {
		t.Fatalf("odd path: %d", w.Code)
	}
	r := httptest.NewRequest("POST", "https://demo.monbooru.com/images/1/note", strings.NewReader(strings.Repeat("a", maxBody+1)))
	r.Header.Set("Cookie", ck)
	rec := httptest.NewRecorder()
	g.ServeHTTP(rec, r)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("large body: %d", rec.Code)
	}
	if w := do(g, "GET", "elsewhere.example", "/", nil, ck); w.Code != http.StatusNotFound {
		t.Fatalf("other host: %d", w.Code)
	}
}

func TestStartRefusals(t *testing.T) {
	g, _ := testGate(t, 10, nil)
	if w := do(g, "POST", "demo.monbooru.com", "/start", map[string]string{"Origin": "https://evil.example", "X-Real-Ip": "10.0.0.1"}, ""); w.Code != http.StatusForbidden {
		t.Fatalf("other origin: %d", w.Code)
	}
	if w := do(g, "POST", "demo.monbooru.com", "/start", map[string]string{"X-Real-Ip": "10.0.0.1"}, ""); w.Code != http.StatusForbidden {
		t.Fatalf("no origin: %d", w.Code)
	}
	if w := do(g, "POST", "demo.monbooru.com", "/start", map[string]string{"Origin": "https://demo.monbooru.com"}, ""); w.Code != http.StatusBadRequest {
		t.Fatalf("no address: %d", w.Code)
	}
	for i := 0; i < 3; i++ {
		if ck, w := startFrom(t, g, "10.0.0.1", ""); ck == "" {
			t.Fatalf("start %d: %d", i, w.Code)
		}
	}
	if _, w := startFrom(t, g, "10.0.0.1", ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("4th from one address: %d", w.Code)
	}
	for i := 2; i <= 4; i++ {
		startFrom(t, g, fmt.Sprintf("10.0.0.%d", i), "")
	}
	if _, w := startFrom(t, g, "10.0.0.5", ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("7th from one /24: %d", w.Code)
	}
}

func TestHourlyStarts(t *testing.T) {
	g, _ := testGate(t, 3, func(c *config) { c.startsHour = 2 })
	ck, _ := startFrom(t, g, "10.0.0.1", "")
	ck, _ = startFrom(t, g, "10.0.0.1", ck)
	if _, w := startFrom(t, g, "10.0.0.1", ck); w.Code != http.StatusTooManyRequests {
		t.Fatalf("third start this hour: %d", w.Code)
	}
}

func TestFullAndRestart(t *testing.T) {
	g, f := testGate(t, 2, nil)
	a, _ := startFrom(t, g, "10.0.0.1", "")
	b, _ := startFrom(t, g, "10.0.1.1", "")
	if _, w := startFrom(t, g, "10.0.2.1", ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("full: %d %s", w.Code, w.Header().Get("Location"))
	}
	if p := do(g, "GET", "demo.monbooru.com", "/", nil, ""); !strings.Contains(p.Body.String(), "The demo is full") {
		t.Fatalf("start page when full: %s", p.Body)
	}
	if ck, w := startFrom(t, g, "10.0.0.1", a); ck != "" || w.Header().Get("Location") != "/" {
		t.Fatalf("restart when full gave %q %d", ck, w.Code)
	}
	if !strings.Contains(do(g, "GET", "demo.monbooru.com", "/", nil, a).Body.String(), "copy 1") {
		t.Fatal("the old copy was lost when full")
	}
	stops := f.stopCount()
	if !strings.Contains(do(g, "GET", "demo.monbooru.com", "/", nil, b).Body.String(), "copy 2") {
		t.Fatal("the second copy does not answer")
	}
	g.free(g.slots[1])
	a2, _ := startFrom(t, g, "10.0.0.1", a)
	if a2 == "" || a2 == a {
		t.Fatal("restart with a free slot gave no new copy")
	}
	time.Sleep(200 * time.Millisecond)
	if f.stopCount() <= stops+1 {
		t.Fatal("the old copy was not stopped")
	}
	if !isStartPage(do(g, "GET", "demo.monbooru.com", "/", nil, a)) {
		t.Fatal("the old cookie still reaches a copy")
	}
}

func TestClosed(t *testing.T) {
	g, _ := testGate(t, 2, nil)
	if err := os.WriteFile(g.c.closedFile, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if ck, w := startFrom(t, g, "10.0.0.1", ""); ck != "" || w.Header().Get("Location") != "/" {
		t.Fatalf("closed start: %q %d", ck, w.Code)
	}
	if p := do(g, "GET", "demo.monbooru.com", "/", nil, ""); !strings.Contains(p.Body.String(), "closed") {
		t.Fatal("start page does not say closed")
	}
	os.Remove(g.c.closedFile)
	g.dayBytes.Store(g.c.daily)
	if ck, _ := startFrom(t, g, "10.0.0.1", ""); ck != "" {
		t.Fatal("started past the daily traffic")
	}
}

func TestTraffic(t *testing.T) {
	g, f := testGate(t, 1, func(c *config) { c.traffic = 3000 })
	f.body = strings.Repeat("x", 1000)
	ck, _ := startFrom(t, g, "10.0.0.1", "")
	codes := []int{}
	for i := 0; i < 6; i++ {
		w := do(g, "GET", "demo.monbooru.com", "/", nil, ck)
		codes = append(codes, w.Code)
	}
	if codes[0] != 200 || codes[5] == 200 {
		t.Fatalf("codes %v", codes)
	}
}

func TestIdleAndPolls(t *testing.T) {
	g, _ := testGate(t, 2, nil)
	now := time.Now()
	g.now = func() time.Time { return now }
	ck, _ := startFrom(t, g, "10.0.0.1", "")
	for i := 0; i < 12; i++ {
		now = now.Add(time.Minute)
		do(g, "GET", "demo.monbooru.com", "/internal/job/status", nil, ck)
	}
	g.tick()
	time.Sleep(100 * time.Millisecond)
	if !isStartPage(do(g, "GET", "demo.monbooru.com", "/", nil, ck)) {
		t.Fatal("polling kept the copy alive")
	}
	ck, _ = startFrom(t, g, "10.0.0.1", "")
	for i := 0; i < 40; i++ {
		now = now.Add(time.Minute)
		do(g, "GET", "demo.monbooru.com", "/tags", nil, ck)
		g.tick()
	}
	time.Sleep(100 * time.Millisecond)
	if !isStartPage(do(g, "GET", "demo.monbooru.com", "/", nil, ck)) {
		t.Fatal("a copy outlived its life")
	}
}

func TestHugeHeadersAreRefusedAndCounted(t *testing.T) {
	g, f := testGate(t, 1, func(c *config) { c.traffic = 1 << 20 })
	ck, _ := startFrom(t, g, "10.0.0.1", "")
	f.mu.Lock()
	srv := f.srv[1]
	f.mu.Unlock()
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Big", strings.Repeat("x", 200<<10))
	})
	if w := do(g, "GET", "demo.monbooru.com", "/", nil, ck); w.Code == http.StatusOK {
		t.Fatal("a 200 KB header went through")
	}
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Big", strings.Repeat("x", 60<<10))
	})
	for i := 0; i < 30; i++ {
		do(g, "GET", "demo.monbooru.com", "/", nil, ck)
	}
	if g.dayBytes.Load() < 1<<20 {
		t.Fatalf("headers were not counted: %d bytes", g.dayBytes.Load())
	}
}

func TestStartDoesNotEndAnotherVisitorsCopy(t *testing.T) {
	g, _ := testGate(t, 2, nil)
	a, _ := startFrom(t, g, "10.0.0.1", "")
	g.mu.Lock()
	g.slots[0].id = "someone-else"
	g.mu.Unlock()
	b, _ := startFrom(t, g, "10.0.0.1", a)
	if b == "" {
		t.Fatal("no new copy")
	}
	time.Sleep(200 * time.Millisecond)
	g.mu.Lock()
	st := g.slots[0].state
	g.mu.Unlock()
	if st != live {
		t.Fatal("the start ended a copy that is no longer the visitor's")
	}
}

func TestWideHourlyLimit(t *testing.T) {
	g, _ := testGate(t, 40, func(c *config) { c.startsHour = 2; c.perNet = 99; c.busyShare = 2 })
	n := 0
	for i := 0; i < 10; i++ {
		if ck, _ := startFrom(t, g, fmt.Sprintf("2001:db8:1:%x::1", i), ""); ck != "" {
			n++
		}
	}
	if n != 6 {
		t.Fatalf("%d starts from one /48 in an hour, want 6", n)
	}
}

func TestAddressesForgotten(t *testing.T) {
	g, _ := testGate(t, 2, nil)
	now := time.Now()
	g.now = func() time.Time { return now }
	startFrom(t, g, "10.0.0.1", "")
	g.tick()
	if len(g.starts) != 2 {
		t.Fatal("the address and its network were not kept for the hourly limits")
	}
	now = now.Add(61 * time.Minute)
	g.tick()
	if len(g.starts) != 0 {
		t.Fatal("the address was kept past the hour")
	}
}

func TestCounts(t *testing.T) {
	g, _ := testGate(t, 4, nil)
	now := time.Now()
	g.now = func() time.Time { return now }
	first, _ := startFrom(t, g, "10.0.0.1", "")
	startFrom(t, g, "10.0.0.1", first)
	startFrom(t, g, "10.0.1.1", "")
	if want := (counts{Visits: 2, Starts: 3}); g.snapshot().Counts != want {
		t.Fatalf("two visitors, one of them twice: %+v", g.snapshot().Counts)
	}
	for range 10 {
		startFrom(t, g, "10.0.1.1", "")
	}
	c := g.snapshot().Counts
	if c.Visits != 2 || c.Refused == 0 || c.Starts+c.Refused != 13 {
		t.Fatalf("a visitor past the limits: %+v", c)
	}
	now = now.Add(61 * time.Minute)
	g.tick()
	time.Sleep(100 * time.Millisecond)
	startFrom(t, g, "10.0.0.1", "")
	if got := g.snapshot().Counts.Visits; got != 3 {
		t.Fatalf("back an hour later: %d visits", got)
	}
	s := do(g, "GET", "demo.monbooru.com", "/.demo/status.json", nil, "").Body.String()
	if !strings.Contains(s, `"counts":{"visits":3,`) || strings.Contains(s, "10.0.") {
		t.Fatalf("status: %s", s)
	}
}

type brokenCopies struct{ *fakeCopies }

func (brokenCopies) start(int) error { return errors.New("no copy") }

func TestFailedStartIsCounted(t *testing.T) {
	g, f := testGate(t, 1, nil)
	g.st = brokenCopies{f}
	if _, w := startFrom(t, g, "10.0.0.1", ""); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("a copy that does not start: %d", w.Code)
	}
	if want := (counts{Visits: 1, Failed: 1}); g.snapshot().Counts != want {
		t.Fatalf("a failed start: %+v", g.snapshot().Counts)
	}
}

func TestBusyLimits(t *testing.T) {
	g, _ := testGate(t, 5, nil)
	for i := 1; i <= 4; i++ {
		startFrom(t, g, fmt.Sprintf("10.0.%d.1", i), "")
	}
	if _, w := startFrom(t, g, "10.0.1.1", ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("second copy when nearly full: %d", w.Code)
	}
}

func TestLinkedSocketIsDropped(t *testing.T) {
	g, f := testGate(t, 2, nil)
	a, _ := startFrom(t, g, "10.0.0.1", "")
	b, _ := startFrom(t, g, "10.0.1.1", "")
	os.Remove(f.path(2))
	if err := os.Symlink(f.path(1), f.path(2)); err != nil {
		t.Fatal(err)
	}
	g.slots[1].tr.CloseIdleConnections()
	if body := do(g, "GET", "demo.monbooru.com", "/", nil, b).Body.String(); strings.Contains(body, "copy 1") {
		t.Fatal("followed the link to another copy")
	}
	g.tick()
	time.Sleep(300 * time.Millisecond)
	if !isStartPage(do(g, "GET", "demo.monbooru.com", "/", nil, b)) {
		t.Fatal("the slot with a link was not taken back")
	}
	if !strings.Contains(do(g, "GET", "demo.monbooru.com", "/", nil, a).Body.String(), "copy 1") {
		t.Fatal("the other copy was hurt")
	}
}

func TestStartPage(t *testing.T) {
	g, _ := testGate(t, 2, nil)
	p := do(g, "GET", "demo.monbooru.com", "/", nil, "")
	if p.Code != 200 || !strings.Contains(p.Body.String(), `action="/start"`) || !strings.Contains(p.Header().Get("Content-Security-Policy"), "form-action https://demo.monbooru.com") {
		t.Fatalf("start page: %d %s", p.Code, p.Header())
	}
	if !strings.Contains(p.Body.String(), `href="/.demo/favicon.png"`) || !strings.Contains(p.Header().Get("Content-Security-Policy"), "img-src 'self'") {
		t.Fatal("no icon on the start page")
	}
	if ic := do(g, "GET", "demo.monbooru.com", "/.demo/favicon.png", nil, ""); ic.Code != 200 || ic.Header().Get("Content-Type") != "image/png" || !strings.HasPrefix(ic.Body.String(), "\x89PNG") {
		t.Fatalf("icon: %d %s", ic.Code, ic.Header().Get("Content-Type"))
	}
	if !strings.Contains(p.Body.String(), "mailto:monbooru@proton.me") {
		t.Fatal("no contact on the start page")
	}
	if do(g, "GET", "demo.monbooru.com", "/start", nil, "").Code != http.StatusSeeOther {
		t.Fatal("GET /start does not go back to the start page")
	}
	s := do(g, "GET", "demo.monbooru.com", "/.demo/status.json", nil, "")
	if !strings.Contains(s.Body.String(), `"gate":1`) {
		t.Fatalf("status: %s", s.Body)
	}
	if do(g, "POST", "demo.monbooru.com", "/.demo/status.json", nil, "").Code != http.StatusMethodNotAllowed {
		t.Fatal("post on the status")
	}
	if do(g, "POST", "demo.monbooru.com", "/", nil, "").Code != http.StatusForbidden {
		t.Fatal("post on the start page")
	}
	for _, host := range []string{"monbooru.com", "other.example"} {
		if do(g, "GET", host, "/", nil, "").Code != http.StatusNotFound {
			t.Fatalf("%s answered", host)
		}
	}
}

func isStartPage(w *httptest.ResponseRecorder) bool {
	return w.Code == http.StatusOK && strings.Contains(w.Body.String(), "<title>monbooru demo</title>")
}

func TestClassify(t *testing.T) {
	var out strings.Builder
	in := "GET /{$}\nPOST /images/{id}/tags\nPOST /settings/auth/password\nGET /api/v1/images/{id}\nPOST /images/{id}/lookup\nGET /internal/plugins/pairing\n"
	if err := classify(strings.NewReader(in), &out); err != nil {
		t.Fatal(err)
	}
	if out.String() != "GET /{$}\nPOST /images/{id}/tags\n" {
		t.Fatalf("got %q", out.String())
	}
}

func TestCopyHeaders(t *testing.T) {
	g, _ := testGate(t, 1, nil)
	ck, _ := startFrom(t, g, "203.0.113.9", "")
	w := do(g, "GET", "demo.monbooru.com", "/", nil, ck)
	if !strings.HasPrefix(w.Body.String(), "copy 1") {
		t.Fatalf("no copy: %s", w.Body)
	}
	for _, k := range []string{"Set-Cookie", "Service-Worker-Allowed"} {
		if v := w.Header().Get(k); v != "" {
			t.Errorf("%s from a copy got through: %q", k, v)
		}
	}
}

func TestEndedCopySendsTheTabHome(t *testing.T) {
	g, _ := testGate(t, 1, nil)
	w := do(g, "GET", "demo.monbooru.com", "/internal/job/status", map[string]string{"Hx-Request": "true"}, "__Host-demo=gone")
	if w.Code != http.StatusForbidden || w.Header().Get("Hx-Redirect") != "/" {
		t.Errorf("an ended copy answers %d, Hx-Redirect %q", w.Code, w.Header().Get("Hx-Redirect"))
	}
}
