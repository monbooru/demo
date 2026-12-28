package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const API = 1

type config struct {
	listen      string
	slots       int
	sockPattern string
	startCmd    string
	stopCmd     string
	copyHost    string
	appHost     string
	startURL    *url.URL
	secure      bool
	idle        time.Duration
	busyIdle    time.Duration
	life        time.Duration
	busyShare   float64
	perAddr     int
	perNet      int
	startsHour  int
	traffic     int64
	daily       int64
	closedFile  string
	versionFile string
	startWait   time.Duration
}

func parseConfig(args []string) (*config, error) {
	fs := flag.NewFlagSet("gate", flag.ContinueOnError)
	c := &config{}
	var start string
	fs.StringVar(&c.listen, "listen", "/run/gate/gate.sock", "unix socket Caddy reaches the gate on, or tcp:host:port for a local test")
	fs.IntVar(&c.slots, "slots", 20, "number of copies at once")
	fs.StringVar(&c.sockPattern, "sock", "/run/demo/%02d/s/app.sock", "socket of slot n")
	fs.StringVar(&c.startCmd, "start-cmd", "systemctl --no-ask-password start demo@%02d.service", "command that starts slot n")
	fs.StringVar(&c.stopCmd, "stop-cmd", "systemctl --no-ask-password stop demo@%02d.service", "command that stops slot n")
	fs.StringVar(&c.copyHost, "copy-host", "demo.monbooru.com", "host the copies answer on")
	fs.StringVar(&c.appHost, "app-host", "demo.monbooru.com", "host monbooru's base_url names in the template, sent to the copies")
	fs.StringVar(&start, "start-url", "https://monbooru.com/demo/", "address of the start page")
	fs.BoolVar(&c.secure, "secure", true, "HTTPS only cookies")
	fs.DurationVar(&c.idle, "idle", 10*time.Minute, "a copy ends after this long without a click")
	fs.DurationVar(&c.busyIdle, "busy-idle", 3*time.Minute, "the same, once the demo is nearly full")
	fs.DurationVar(&c.life, "life", 30*time.Minute, "a copy ends after this long in all")
	fs.Float64Var(&c.busyShare, "busy-share", 0.8, "share of slots in use from which the stricter limits apply")
	fs.IntVar(&c.perAddr, "per-addr", 3, "copies per address")
	fs.IntVar(&c.perNet, "per-net", 6, "copies per IPv4 /24 or IPv6 /48")
	fs.IntVar(&c.startsHour, "starts-hour", 10, "starts per address per hour")
	fs.Int64Var(&c.traffic, "traffic", 500<<20, "bytes a copy may send")
	fs.Int64Var(&c.daily, "daily", 600<<30, "bytes all copies may send in a UTC day")
	fs.StringVar(&c.closedFile, "closed-file", "/var/lib/demo/closed", "while this file exists, nobody can start a copy")
	fs.StringVar(&c.versionFile, "version-file", "/var/lib/demo/current/manifest.json", "manifest of the template in use, shown in the status")
	fs.DurationVar(&c.startWait, "start-wait", 30*time.Second, "how long a copy has to answer")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	u, err := url.Parse(start)
	if err != nil || u.Host == "" || !strings.HasSuffix(u.Path, "/") {
		return nil, fmt.Errorf("start-url %q must be an absolute address ending in /", start)
	}
	c.startURL = u
	if c.slots < 1 || c.slots > 99 {
		return nil, errors.New("slots must be between 1 and 99")
	}
	return c, nil
}

func main() {
	if len(os.Args) == 2 && os.Args[1] == "-api" {
		fmt.Println(API)
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "-classify" {
		if err := classify(os.Stdin, os.Stdout); err != nil {
			log.Fatal(err)
		}
		return
	}
	c, err := parseConfig(os.Args[1:])
	if err != nil {
		log.Fatal(err)
	}
	g := newGate(c, commandStarter{c})
	g.stopAll()
	go g.sweep()
	l, err := listen(c.listen)
	if err != nil {
		log.Fatal(err)
	}
	srv := &http.Server{
		Handler:           g,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      2 * time.Minute,
		IdleTimeout:       time.Minute,
		MaxHeaderBytes:    32 << 10,
	}
	log.Printf("gate %d: %d slots, copies on %s, start page %s", API, c.slots, c.copyHost, c.startURL)
	log.Fatal(srv.Serve(l))
}

func listen(at string) (net.Listener, error) {
	if addr, ok := strings.CutPrefix(at, "tcp:"); ok {
		return net.Listen("tcp", addr)
	}
	_ = os.Remove(at)
	l, err := net.Listen("unix", at)
	if err != nil {
		return nil, err
	}
	return l, os.Chmod(at, 0o660)
}
