package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/igor-zatochniy/seo-release-guard/examples/storefront"
	"github.com/igor-zatochniy/seo-release-guard/internal/fixture"
	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
	"go.yaml.in/yaml/v3"
)

func TestDesktopDemo(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	t.Setenv("TMP", root)
	t.Setenv("TEMP", root)
	t.Setenv("TMPDIR", root)
	if code, err := start(ctx, []string{"version"}, nil); err != nil || code != 0 {
		t.Fatal("explicit CLI arguments must bypass desktop detection")
	}
	if code, err := start(ctx, nil, func() func(string) error { return nil }); err != nil || code != 0 {
		t.Fatal("missing desktop must fall back to help")
	}
	var opened string
	open := func(path string) error {
		opened = path
		return nil
	}
	code, err := start(ctx, nil, func() func(string) error { return open })
	if err != nil || code != 1 || filepath.Base(opened) != "report.html" {
		t.Fatalf("desktop demo: %q, exit %d, %v", opened, code, err)
	}
	html, err := os.ReadFile(opened)
	if err != nil || !bytes.Contains(html, []byte("demo-partial")) {
		t.Fatalf("missing demo report: %v", err)
	}
	unavailable := errors.New("no HTML handler")
	code, err = start(ctx, nil, func() func(string) error {
		return func(string) error { return unavailable }
	})
	if code != 3 || !errors.Is(err, unavailable) {
		t.Fatalf("lost desktop error: %d, %v", code, err)
	}
}

func TestPipelineManifests(t *testing.T) {
	for _, file := range []string{"action.yml", ".github/workflows/ci.yml", ".github/workflows/storefront.yml"} {
		raw, e := os.ReadFile(filepath.Join("..", "..", file))
		if e != nil {
			t.Fatal(e)
		}
		var config map[string]any
		if e = yaml.Unmarshal(raw, &config); e != nil || config["name"] == nil {
			t.Fatalf("%s: %v", file, e)
		}
	}
}

func TestLiveCheckAndReplay(t *testing.T) {
	config := filepath.Join("..", "..", "examples", "storefront", "guard.yaml")
	p, e := guard.Parse(storefront.YAML, storefront.CSV)
	if e != nil {
		t.Fatal(e)
	}
	a := httptest.NewServer(fixture.Store(p, "unchanged", "live"))
	defer a.Close()
	b := httptest.NewServer(fixture.Store(p, "fixed", "release"))
	defer b.Close()
	dir := t.TempDir()
	t.Setenv("SEO_GUARD_PRODUCTION_AUTH", "")
	t.Setenv("SEO_GUARD_CANDIDATE_AUTH", "")
	check := func(code int, args ...string) {
		t.Helper()
		rc, e := run(t.Context(), args)
		if rc != code || code != 3 && e != nil {
			t.Fatalf("%v: got %d %v, want %d", args, rc, e, code)
		}
	}
	check(0, "version")
	check(0, "validate", "--config", config)
	check(0, "plan", "--config", config)
	check(0, "check", "--local", "--config", config, "--production", a.URL, "--candidate", b.URL, "--baseline-build", "live", "--build", "release", "--out", dir, "--rps", "500")
	base, cand := filepath.Join(dir, "baseline.json"), filepath.Join(dir, "candidate.json")
	check(0, "explain", "--case", "sencha-uk-S100", "--result", filepath.Join(dir, "result.json"))
	check(0, "replay", "--config", config, "--baseline", base, "--snapshot", cand, "--out", filepath.Join(dir, "replayed"))
	for _, tc := range []struct {
		production, candidate string
		code                  int
	}{
		{"live", "release", 0},
		{"other", "release", 3},
		{"live", "other", 3},
		{"release", "live", 3},
	} {
		check(tc.code, "replay", "--config", config, "--baseline", base, "--snapshot", cand,
			"--baseline-build", tc.production, "--build", tc.candidate,
			"--out", filepath.Join(dir, tc.production+"-"+tc.candidate))
	}
	check(0, "check", "--local", "--config", config, "--baseline", base, "--candidate", b.URL, "--build", "release", "--out", filepath.Join(dir, "from-base"), "--rps", "500")
	check(3, "check", "--local", "--config", config, "--baseline", base, "--candidate", b.URL, "--build", "release", "--baseline-build", "different")
	check(3, "check", "--config", config, "--production", a.URL, "--candidate", a.URL)
	check(3, "check", "--config", config, "--production", a.URL, "--candidate", b.URL)
	check(3, "check", "--local", "--config", config, "--production", a.URL, "--candidate", b.URL, "--baseline-build", "live", "--build", "stale", "--out", filepath.Join(dir, "wrong"), "--rps", "500")
	check(1, "demo", "--scenario", "partial", "--out", filepath.Join(dir, "blocked"))
	check(2, "demo", "--scenario", "fixed", "--require-ui", "--out", filepath.Join(dir, "noui"))
	check(3, "demo", "--scenario", "unsupported")
	check(3, "demo", "--scenario", "fixed", "--out", base)
	if _, e := os.Stat(filepath.Join(dir, "blocked", "report.html")); e != nil {
		t.Fatal(e)
	}
}

func TestInitThenCheckClosedStaging(t *testing.T) {
	t.Setenv("SEO_GUARD_PRODUCTION_AUTH", "")
	t.Setenv("SEO_GUARD_CANDIDATE_AUTH", "")
	// The store answers with absolute links to its own address, like a typical CMS.
	serve := func(robots, broken string) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			self := "http://" + r.Host
			switch r.URL.Path {
			case "/robots.txt":
				fmt.Fprint(w, robots)
			case "/sitemap.xml":
				fmt.Fprintf(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>%[1]s/</loc></url><url><loc>%[1]s/tea/</loc></url></urlset>`, self)
			case "/", "/tea/":
				target := r.URL.Path
				if target == broken {
					target = "/"
				}
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprintf(w, `<html><head><link rel="canonical" href="%s%s"></head><body></body></html>`, self, target)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	live := serve("User-agent: *\nAllow: /\n", "")
	dir := t.TempDir()
	config := filepath.Join(dir, "client", "guard.yaml")
	try := func(code int, args ...string) {
		t.Helper()
		rc, err := run(t.Context(), args)
		if rc != code || code != 3 && err != nil || code == 3 && err == nil {
			t.Fatalf("%v: got %d %v, want %d", args, rc, err, code)
		}
	}
	setup := []string{"init", "--local", "--rps", "500", "--production", live.URL, "--config", config}
	try(3, "init", "--local", "--config", config)
	try(0, setup...)
	try(0, "validate", "--config", config)
	try(3, setup...)
	try(0, append(setup, "--force")...)
	check := func(preview *httptest.Server, out string, extra ...string) []string {
		return append([]string{"check", "--local", "--rps", "500", "--retries", "0", "--config", config,
			"--production", live.URL, "--candidate", preview.URL, "--out", filepath.Join(dir, out)}, extra...)
	}
	const closed = "User-agent: *\nDisallow: /\n"
	good, bad := serve(closed, ""), serve(closed, "/tea/")
	try(1, check(good, "undeclared")...)
	try(1, check(bad, "broken", "--staging-closed")...)
	try(0, check(good, "before", "--staging-closed")...)
	html, err := os.ReadFile(filepath.Join(dir, "before", "report.html"))
	if err != nil || !bytes.Contains(html, []byte("After the launch")) {
		t.Fatalf("report does not mention closed staging: %v", err)
	}
	// After the release the same contract runs on the public address, and the
	// snapshot taken before it stands in for the old site.
	try(0, "check", "--local", "--rps", "500", "--config", config, "--baseline", filepath.Join(dir, "before", "baseline.json"),
		"--max-age", "720h", "--candidate", live.URL, "--out", filepath.Join(dir, "after"))
	try(3, check(live, "public", "--staging-closed")...)
}

func TestInitWithRedirectTable(t *testing.T) {
	serve := func(moved bool) *httptest.Server {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			self, page := "http://"+r.Host, "/old/"
			if moved {
				page = "/new/"
			}
			switch {
			case r.URL.Path == "/robots.txt":
				fmt.Fprint(w, "User-agent: *\nAllow: /\n")
			case r.URL.Path == "/sitemap.xml":
				fmt.Fprintf(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>%s/</loc></url><url><loc>%[1]s/old/</loc></url></urlset>`, self)
			case moved && r.URL.Path == "/old/":
				http.Redirect(w, r, self+"/new/", http.StatusPermanentRedirect)
			case r.URL.Path == "/" || r.URL.Path == page:
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprintf(w, `<html><head><link rel="canonical" href="%s%s"></head></html>`, self, r.URL.Path)
			default:
				http.NotFound(w, r)
			}
		}))
		t.Cleanup(srv.Close)
		return srv
	}
	live, next := serve(false), serve(true)
	dir := t.TempDir()
	config, table, review := filepath.Join(dir, "guard.yaml"), filepath.Join(dir, "map.csv"), filepath.Join(dir, "redirects-review.csv")
	setup := []string{"init", "--local", "--rps", "500", "--production", live.URL, "--config", config, "--redirects", table, "--redirect-status", "308", "--lang", "uk"}
	check := []string{"check", "--local", "--rps", "500", "--config", config, "--production", live.URL, "--candidate", next.URL, "--staging-closed", "--lang", "uk", "--out", filepath.Join(dir, "out")}
	for _, step := range []struct {
		table, review string
		args          []string
		code          int
	}{
		{"", "", setup, 3},
		{"Стара;Нова\n/old/;/new/\n/typo/;/new/\n", "3;/typo/;/new/;стара адреса не відкривається на чинному сайті: HTTP 404", setup, 0},
		{"", "", check, 1}, // The new site does not redirect the address with a typing error.
		{"Стара;Нова\n/old/;/new/\n", "", append(setup, "--force"), 0},
		{"", "", check, 0},
		{"", "", append(check, "--lang", "pl"), 3},
	} {
		if step.table != "" {
			if err := os.WriteFile(table, []byte(step.table), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		rc, err := run(t.Context(), step.args)
		if rc != step.code {
			t.Fatalf("%v: got %d %v, want %d", step.args, rc, err, step.code)
		}
		if step.table == "" {
			continue
		}
		raw, err := os.ReadFile(review)
		if step.review == "" && !os.IsNotExist(err) || step.review != "" && !strings.Contains(string(raw), step.review) {
			t.Fatalf("review: %v\n%s", err, raw)
		}
	}
}

func TestScanTime(t *testing.T) {
	for pages, want := range map[int]time.Duration{1: 3 * time.Minute, 200: 4 * time.Minute, 300: 5 * time.Minute, 1000: 14 * time.Minute} {
		if got := scanTime(pages, 2); got != want {
			t.Errorf("%d pages: %s, want %s", pages, got, want)
		}
	}
}
