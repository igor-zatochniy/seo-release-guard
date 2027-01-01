package main

import (
	"bytes"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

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
