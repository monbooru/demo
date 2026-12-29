package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

type state int

const (
	free state = iota
	starting
	live
	stopping
)

type slot struct {
	n       int
	state   state
	id      string
	addr    string
	net     string
	since   time.Time
	seen    time.Time
	proxy   *httputil.ReverseProxy
	tr      *http.Transport
	sent    atomic.Int64
	probing atomic.Bool
}

type starter interface {
	start(n int) error
	stop(n int) error
	dial(n int) (net.Conn, error)
}

type commandStarter struct{ c *config }

func run(pattern string, n int) error {
	f := strings.Fields(fmt.Sprintf(pattern, n))
	if out, err := exec.Command(f[0], f[1:]...).CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", strings.Join(f, " "), err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (s commandStarter) start(n int) error { return run(s.c.startCmd, n) }
func (s commandStarter) stop(n int) error  { return run(s.c.stopCmd, n) }

func (s commandStarter) dial(n int) (net.Conn, error) {
	return dialSocket(fmt.Sprintf(s.c.sockPattern, n))
}

func dialSocket(path string) (net.Conn, error) {
	fd, err := unix.Openat2(unix.AT_FDCWD, path, &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: unix.RESOLVE_NO_SYMLINKS})
	if err != nil {
		return nil, err
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return nil, err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFSOCK {
		return nil, errors.New("not a socket")
	}
	return net.DialTimeout("unix", fmt.Sprintf("/proc/self/fd/%d", fd), 5*time.Second)
}

type counts struct {
	Visits  int64 `json:"visits"`
	Starts  int64 `json:"starts"`
	Refused int64 `json:"refused"`
	Failed  int64 `json:"failed"`
}

type gate struct {
	c         *config
	st        starter
	mu        sync.Mutex
	slots     []*slot
	starts    map[string][]time.Time
	day       string
	dayBytes  atomic.Int64
	fullSince time.Time
	counts    counts
	cookie    string
	now       func() time.Time
}

func newGate(c *config, st starter) *gate {
	g := &gate{c: c, st: st, starts: map[string][]time.Time{}, cookie: "demo", now: time.Now}
	if c.secure {
		g.cookie = "__Host-demo"
	}
	formAction = g.origin()
	for i := 1; i <= c.slots; i++ {
		g.slots = append(g.slots, &slot{n: i})
	}
	return g
}

func (g *gate) stopAll() {
	for _, s := range g.slots {
		if err := g.st.stop(s.n); err != nil {
			log.Printf("slot %d: %v", s.n, err)
		}
	}
}

func (g *gate) origin() string {
	if g.c.secure {
		return "https://" + g.c.host
	}
	return "http://" + g.c.host
}

func (g *gate) closed() bool {
	if _, err := os.Stat(g.c.closedFile); err == nil {
		return true
	}
	return g.dayBytes.Load() >= g.c.daily
}

func client(r *http.Request) (addr, wide string, ok bool) {
	v := r.Header.Values("X-Real-Ip")
	if len(v) != 1 {
		return "", "", false
	}
	a, err := netip.ParseAddr(strings.TrimSpace(v[0]))
	if err != nil {
		return "", "", false
	}
	a = a.Unmap()
	n, w := 32, 24
	if a.Is6() {
		n, w = 64, 48
	}
	p, _ := a.Prefix(n)
	q, _ := a.Prefix(w)
	return p.String(), q.String(), true
}

func (g *gate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !canonical(r) {
		http.Error(w, msgRefused, http.StatusBadRequest)
		return
	}
	if r.ContentLength > maxBody {
		http.Error(w, msgRefused, http.StatusRequestEntityTooLarge)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	if r.Host != g.c.host {
		http.NotFound(w, r)
		return
	}
	switch r.URL.Path {
	case "/start":
		if r.Method != http.MethodPost {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		g.start(w, r)
		return
	case statusPath:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, msgRefused, http.StatusMethodNotAllowed)
			return
		}
		g.status(w)
		return
	case iconPath:
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, msgRefused, http.StatusMethodNotAllowed)
			return
		}
		serveFavicon(w)
		return
	}
	proxy := g.session(r)
	if proxy == nil {
		navigation := r.Method == http.MethodGet && r.Header.Get("Hx-Request") == "" &&
			(r.Header.Get("Sec-Fetch-Dest") == "" || r.Header.Get("Sec-Fetch-Dest") == "document")
		switch {
		case navigation && r.URL.Path == "/":
			g.startPage(w)
		case navigation:
			http.Redirect(w, r, "/", http.StatusSeeOther)
		default:
			if r.Header.Get("Hx-Request") != "" {
				w.Header().Set("Hx-Redirect", "/")
			}
			http.Error(w, msgRefused, http.StatusForbidden)
		}
		return
	}
	switch judge(r) {
	case quiet:
		w.WriteHeader(http.StatusNoContent)
		return
	case refuse:
		http.Error(w, msgRefused, http.StatusForbidden)
		return
	case offline:
		http.Error(w, msgOffline, http.StatusForbidden)
		return
	}
	proxy.ServeHTTP(w, r)
}

func (g *gate) session(r *http.Request) *httputil.ReverseProxy {
	ck, err := r.Cookie(g.cookie)
	if err != nil || ck.Value == "" {
		return nil
	}
	poll := pollPath.MatchString(r.URL.Path)
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, s := range g.slots {
		if s.state == live && s.id == ck.Value {
			if !poll {
				s.seen = g.now()
			}
			return s.proxy
		}
	}
	return nil
}

func (g *gate) usedLocked() int {
	n := 0
	for _, s := range g.slots {
		if s.state != free {
			n++
		}
	}
	return n
}

func (g *gate) busyLocked() bool {
	return float64(g.usedLocked()) >= g.c.busyShare*float64(len(g.slots))
}

func (g *gate) start(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != g.origin() {
		message(w, http.StatusForbidden, msgRefused, "/")
		return
	}
	addr, wide, ok := client(r)
	if !ok {
		message(w, http.StatusBadRequest, msgRefused, "/")
		return
	}
	if g.closed() {
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	now := g.now()
	var old *slot
	oldID := ""
	if ck, err := r.Cookie(g.cookie); err == nil && ck.Value != "" {
		oldID = ck.Value
	}
	g.mu.Lock()
	for _, s := range g.slots {
		if oldID != "" && s.state == live && s.id == oldID {
			old = s
		}
	}
	if g.recentLocked(addr, now) >= g.c.startsHour || g.recentLocked(wide, now) >= 3*g.c.startsHour {
		g.counts.Refused++
		g.mu.Unlock()
		message(w, http.StatusTooManyRequests, "You started the demo many times this hour. Try again later.", "/")
		return
	}
	perAddr := g.c.perAddr
	if g.busyLocked() {
		perAddr = 1
	}
	mine, near := 0, 0
	var pick *slot
	for _, s := range g.slots {
		if s.state != free && s != old {
			if s.addr == addr {
				mine++
			}
			if s.net == wide {
				near++
			}
		}
		if s.state == free && pick == nil {
			pick = s
		}
	}
	if mine >= perAddr || near >= g.c.perNet {
		if old == nil {
			g.counts.Refused++
		}
		g.mu.Unlock()
		if old != nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		message(w, http.StatusTooManyRequests, "You already have demos open. Close one, or wait for it to end.", "/")
		return
	}
	if pick == nil {
		g.mu.Unlock()
		if old != nil {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	pick.state, pick.addr, pick.net, pick.since = starting, addr, wide, now
	if len(g.starts[addr]) == 0 {
		g.counts.Visits++
	}
	g.starts[addr] = append(g.starts[addr], now)
	g.starts[wide] = append(g.starts[wide], now)
	g.mu.Unlock()

	tr, err := g.boot(pick)
	if err != nil {
		log.Printf("slot %d did not start: %v", pick.n, err)
		g.mu.Lock()
		g.counts.Failed++
		g.mu.Unlock()
		go g.free(pick)
		message(w, http.StatusServiceUnavailable, "The demo did not start. Try again in a moment.", "/")
		return
	}
	id := randomID()
	g.mu.Lock()
	pick.state, pick.id, pick.since, pick.seen, pick.tr = live, id, g.now(), g.now(), tr
	pick.sent.Store(0)
	g.counts.Starts++
	pick.proxy = g.proxyFor(pick, tr)
	if old != nil && old.state == live && old.id == oldID {
		old.state = stopping
		old.id = ""
		go g.free(old)
	}
	g.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: g.cookie, Value: id, Path: "/", Secure: g.c.secure, HttpOnly: true, SameSite: http.SameSiteLaxMode})
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (g *gate) recentLocked(key string, now time.Time) int {
	recent := g.starts[key][:0]
	for _, t := range g.starts[key] {
		if now.Sub(t) < time.Hour {
			recent = append(recent, t)
		}
	}
	g.starts[key] = recent
	return len(recent)
}

func randomID() string {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

func (g *gate) transport(s *slot) *http.Transport {
	n := s.n
	return &http.Transport{
		DialContext:            func(context.Context, string, string) (net.Conn, error) { return g.st.dial(n) },
		ResponseHeaderTimeout:  time.Minute,
		MaxResponseHeaderBytes: 64 << 10,
		IdleConnTimeout:        30 * time.Second,
		MaxIdleConnsPerHost:    8,
	}
}

func (g *gate) boot(s *slot) (*http.Transport, error) {
	if err := g.st.start(s.n); err != nil {
		return nil, err
	}
	tr := g.transport(s)
	deadline := g.now().Add(g.c.startWait)
	for {
		req, _ := http.NewRequest(http.MethodGet, "http://copy/health", nil)
		req.Host = g.c.appHost
		if res, err := tr.RoundTrip(req); err == nil {
			_, _ = io.Copy(io.Discard, res.Body)
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				return tr, nil
			}
		}
		if g.now().After(deadline) {
			tr.CloseIdleConnections()
			return nil, errors.New("no answer from the copy")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

type counted struct {
	io.ReadCloser
	g *gate
	s *slot
}

func (c counted) Read(p []byte) (int, error) {
	n, err := c.ReadCloser.Read(p)
	c.g.dayBytes.Add(int64(n))
	if c.s.sent.Add(int64(n)) > c.g.c.traffic {
		return n, errors.New("traffic limit")
	}
	return n, err
}

func (g *gate) proxyFor(s *slot, tr *http.Transport) *httputil.ReverseProxy {
	to := &url.URL{Scheme: "http", Host: "copy"}
	proto := "http"
	if g.c.secure {
		proto = "https"
	}
	return &httputil.ReverseProxy{
		Transport: tr,
		Rewrite: func(p *httputil.ProxyRequest) {
			p.SetURL(to)
			p.Out.Host = g.c.appHost
			p.Out.Header.Del("Cookie")
			for _, c := range p.In.Cookies() {
				if c.Name != g.cookie {
					p.Out.AddCookie(c)
				}
			}
			for _, h := range []string{"X-Real-Ip", "X-Forwarded-For", "X-Forwarded-Host", "Forwarded"} {
				p.Out.Header.Del(h)
			}
			p.Out.Header.Set("X-Forwarded-Proto", proto)
		},
		ModifyResponse: func(res *http.Response) error {
			head := int64(len(res.Status) + 2)
			for k, v := range res.Header {
				for _, x := range v {
					head += int64(len(k) + len(x) + 4)
				}
			}
			for _, k := range []string{"Set-Cookie", "Service-Worker-Allowed", "Clear-Site-Data", "Strict-Transport-Security", "Alt-Svc"} {
				res.Header.Del(k)
			}
			g.dayBytes.Add(head)
			if s.sent.Add(head) > g.c.traffic {
				return errors.New("traffic limit")
			}
			res.Body = counted{res.Body, g, s}
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) {
			http.Error(w, msgRefused, http.StatusForbidden)
		},
	}
}

func (g *gate) free(s *slot) {
	for attempt := 0; ; attempt++ {
		err := g.st.stop(s.n)
		if err == nil {
			break
		}
		log.Printf("slot %d does not stop (attempt %d): %v", s.n, attempt+1, err)
		time.Sleep(5 * time.Second)
	}
	g.mu.Lock()
	if s.tr != nil {
		s.tr.CloseIdleConnections()
	}
	s.state, s.id, s.addr, s.net, s.proxy, s.tr = free, "", "", "", nil, nil
	g.mu.Unlock()
}

func (g *gate) sweep() {
	for range time.Tick(time.Second) {
		g.tick()
	}
}

func (g *gate) tick() {
	now := g.now()
	day := now.UTC().Format("2006-01-02")
	g.mu.Lock()
	defer g.mu.Unlock()
	if day != g.day {
		g.day = day
		g.dayBytes.Store(0)
	}
	for addr, times := range g.starts {
		if len(times) == 0 || now.Sub(times[len(times)-1]) >= time.Hour {
			delete(g.starts, addr)
		}
	}
	idle := g.c.idle
	if g.busyLocked() {
		idle = g.c.busyIdle
	}
	if g.usedLocked() == len(g.slots) {
		if g.fullSince.IsZero() {
			g.fullSince = now
		}
	} else {
		g.fullSince = time.Time{}
	}
	for _, s := range g.slots {
		switch s.state {
		case live:
			if now.Sub(s.seen) > idle || now.Sub(s.since) > g.c.life || s.sent.Load() > g.c.traffic {
				s.state, s.id = stopping, ""
				go g.free(s)
			} else if s.probing.CompareAndSwap(false, true) {
				go g.probe(s, s.id)
			}
		case starting:
			if now.Sub(s.since) > g.c.startWait+time.Minute {
				s.state = stopping
				go g.free(s)
			}
		}
	}
}

func (g *gate) probe(s *slot, id string) {
	defer s.probing.Store(false)
	c, err := g.st.dial(s.n)
	if err == nil {
		c.Close()
		time.Sleep(2 * time.Second)
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if s.state == live && s.id == id {
		s.state, s.id = stopping, ""
		go g.free(s)
	}
}

type statusDoc struct {
	Gate         int             `json:"gate"`
	Slots        int             `json:"slots"`
	Used         int             `json:"used"`
	FullMinutes  int             `json:"full_minutes"`
	Closed       bool            `json:"closed"`
	TrafficToday int64           `json:"traffic_today"`
	TrafficLimit int64           `json:"traffic_limit"`
	Counts       counts          `json:"counts"`
	Template     json.RawMessage `json:"template"`
}

func (g *gate) snapshot() statusDoc {
	g.mu.Lock()
	d := statusDoc{Gate: API, Slots: len(g.slots), Used: g.usedLocked(), TrafficToday: g.dayBytes.Load(), TrafficLimit: g.c.daily, Counts: g.counts}
	if !g.fullSince.IsZero() {
		d.FullMinutes = int(g.now().Sub(g.fullSince).Minutes())
	}
	g.mu.Unlock()
	d.Closed = g.closed()
	d.Template = json.RawMessage("null")
	if b, err := os.ReadFile(g.c.versionFile); err == nil && json.Valid(b) {
		d.Template = b
	}
	return d
}

func (g *gate) status(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(g.snapshot())
}

func (g *gate) startPage(w http.ResponseWriter) {
	d := g.snapshot()
	state := "open"
	switch {
	case d.Closed:
		state = "closed"
	case d.Used >= d.Slots:
		state = "full"
	}
	w.Header().Set("Cache-Control", "no-store")
	page(w, http.StatusOK, startTmpl, map[string]any{
		"State":  state,
		"Action": "/start",
		"Idle":   int(g.c.idle.Minutes()),
		"Life":   int(g.c.life.Minutes()),
	})
}
