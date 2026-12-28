package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
)

type verdict int

const (
	pass verdict = iota
	refuse
	offline
	quiet
)

const (
	maxBody    = 1 << 20
	statusPath = "/.demo/status.json"
	iconPath   = "/.demo/favicon.png"
	msgRefused = "This is not part of the demo."
	msgOffline = "monloader has no internet access in this demo."
)

var (
	refusedPrefix = regexp.MustCompile(`^/(api|booru|plugins|p|login|logout|setup|upload|health|i)(/|$)|^/settings/|^/internal/(plugin|plugins|monloader|gallery|open-folder|browse|import-files|desktop-power|autotag|batch-transfer|batch-download)(/|$)|^/tags/(global|[^/]+/local)(/|$)|^/images/[^/]+/(transfer|autotag)$`)
	offlinePath   = regexp.MustCompile(`/(lookup|replace|ptr-contrib|ptr-lookup|scheduled-lookup)(/reset)?$|/sources/fetch$|^/internal/batch-lookup|^/tags/ptr-lookup-search$`)
	quietPath     = regexp.MustCompile(`^/internal/plugins/pairing$`)
	previewPath   = regexp.MustCompile(`^/settings/themes/[^/]+/(preview|theme\.css|logo\.png)$`)
	pollPath      = regexp.MustCompile(`^/internal/(job/status|workers|tagger-stats|monloader-status|footer-counts|plugins/pairing)$`)
)

func canonical(r *http.Request) bool {
	p := r.URL.EscapedPath()
	if !strings.HasPrefix(p, "/") || strings.Contains(p, "//") {
		return false
	}
	l := strings.ToLower(p)
	for _, bad := range []string{"%2e", "%2f", "%5c", "%00", "\\"} {
		if strings.Contains(l, bad) {
			return false
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return false
		}
	}
	return true
}

func judge(r *http.Request) verdict {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type"))), "multipart/") {
		return refuse
	}
	p := r.URL.Path
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		if quietPath.MatchString(p) {
			return quiet
		}
		if previewPath.MatchString(p) {
			return pass
		}
	case http.MethodPost, http.MethodPatch, http.MethodDelete:
		if p == "/settings" {
			return refuse
		}
	default:
		return refuse
	}
	if refusedPrefix.MatchString(p) {
		return refuse
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead && offlinePath.MatchString(p) {
		return offline
	}
	return pass
}

var placeholder = regexp.MustCompile(`\{[^}]*\}`)

func classify(in io.Reader, out io.Writer) error {
	sc := bufio.NewScanner(in)
	for sc.Scan() {
		method, pattern, ok := strings.Cut(strings.TrimSpace(sc.Text()), " ")
		if !ok {
			continue
		}
		path := placeholder.ReplaceAllString(strings.TrimSuffix(pattern, "{$}"), "1")
		r := httptest.NewRequest(method, "https://copy"+path, nil)
		if judge(r) == pass {
			if _, err := fmt.Fprintf(out, "%s %s\n", method, pattern); err != nil {
				return err
			}
		}
	}
	return sc.Err()
}
