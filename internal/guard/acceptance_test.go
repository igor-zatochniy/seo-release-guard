package guard_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/igor-zatochniy/seo-release-guard/examples/storefront"
	"github.com/igor-zatochniy/seo-release-guard/internal/fixture"
	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
)

func plan(t testing.TB) *guard.Plan {
	t.Helper()
	p, err := guard.Parse(storefront.YAML, storefront.CSV)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func options() guard.Options {
	o := guard.Defaults()
	o.RPS = 500
	o.Local = true
	o.Retries = 0
	return o
}
func scan(t testing.TB, p *guard.Plan, scenario string) guard.Snapshot {
	t.Helper()
	srv := httptest.NewServer(fixture.Store(p, scenario, scenario))
	defer srv.Close()
	s, e := p.Scan(context.Background(), srv.URL, scenario, options())
	if e != nil {
		t.Fatal(e)
	}
	return s
}
func has(r guard.Result, rule, decision string) bool {
	for _, row := range r.Rows {
		if row.Rule == rule && row.Decision == decision {
			return true
		}
	}
	return false
}
func TestStore(t *testing.T) {
	p := plan(t)
	base := scan(t, p, "unchanged")
	if base.Requests != 23 || len(base.Pages) != 20 {
		t.Fatal(base.Requests)
	}
	for _, tc := range []struct {
		name           string
		code           int
		rule, decision string
	}{
		{"fixed", 0, "SKU-CAN-01", "pass"},
		{"partial", 1, "SKU-CAN-01", "block"},
		{"unchanged", 1, "SKU-CAN-01", "block"},
		{"wrong-product", 1, "SKU-CAN-01", "block"},
		{"wrong-locale", 1, "SKU-CAN-01", "block"},
		{"double", 1, "SKU-CAN-01", "block"},
		{"duplicate", 1, "SKU-CAN-01", "block"},
		{"js-only", 1, "SKU-CAN-01", "block"},
		{"conflict", 1, "SKU-CAN-01", "block"},
		{"preview", 1, "SKU-CAN-01", "block"},
		{"blocked", 1, "CRAWL-01", "block"},
		{"header", 1, "CAT-01", "block"},
		{"heading", 1, "CAT-01", "block"},
		{"noindex", 1, "CAT-01", "block"},
		{"otherbot", 0, "CAT-01", "pass"},
		{"lost-product", 1, "SCHEMA-01", "block"},
		{"invalid-product", 1, "SCHEMA-01", "block"},
		{"limited-product", 2, "SCHEMA-01", "unknown"},
		{"link257", 1, "NAV-01", "block"},
		{"missing-parent", 1, "HTTP-01", "block"},
		{"listed", 1, "XML-03", "block"},
		{"incomplete", 2, "XML-01", "unknown"},
		{"listed-partial", 1, "XML-03", "block"},
		{"bad-map", 1, "XML-01", "block"},
		{"broken-lang", 1, "LANG-01", "block"},
		{"no-return", 1, "LANG-01", "block"},
		{"missing-alternate", 2, "LANG-01", "unknown"},
		{"redirect", 1, "HTTP-01", "block"},
		{"rate-limit", 2, "HTTP-01", "unknown"},
		{"outage", 1, "HTTP-01", "block"},
		{"mixed", 3, "", ""},
		{"login", 2, "PAGE-01", "unknown"},
		{"both", 1, "CAT-01", "block"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := scan(t, p, tc.name)
			result := p.Evaluate(base, s, time.Now())
			if result.Code != tc.code || tc.rule != "" && !has(result, tc.rule, tc.decision) {
				t.Fatal(result.Summary())
			}
			switch tc.name {
			case "fixed":
				if result.Fixed != 8 || result.Received != 20 || result.Blockers != 0 {
					t.Error(result.Summary())
				}
			case "partial":
				if result.Blockers != 1 || result.Fixed != 7 || result.Regressions != 0 || !strings.Contains(result.Summary(), "?sku=S100") {
					t.Error(result.Summary())
				}
			case "unchanged":
				if result.Blockers != 8 {
					t.Error(result.Summary())
				}
			case "link257":
				if !strings.Contains(result.Summary(), "sku=S100") {
					t.Error(result.Summary())
				}
			case "login":
				if result.Blockers != 0 {
					t.Error("login page must not cause metadata failures")
				}
			}
		})
	}
}
func TestChangesComparedByIdentity(t *testing.T) {
	p := plan(t)
	fixed := scan(t, p, "fixed")
	rollback := scan(t, p, "rollback")
	if r := p.Evaluate(fixed, rollback, time.Now()); r.Regressions != 1 || r.Blockers != 1 {
		t.Fatal(r.Summary())
	}
	a, b := scan(t, p, "noindex"), scan(t, p, "fixed-other")
	if r := p.Evaluate(a, b, time.Now()); r.Regressions != 1 || r.Fixed != 1 || r.Code != 1 {
		t.Fatal(r.Summary())
	}
	if r := p.Evaluate(a, a, time.Now()); r.Code != 0 || !has(r, "CAT-01", "warning") {
		t.Fatal(r.Summary())
	}
}
func TestUnknownHeader(t *testing.T) {
	p := plan(t)
	o := options()
	o.AmbiguousHeaders = true
	srv := httptest.NewServer(fixture.Store(p, "header", "cand"))
	defer srv.Close()
	cand, e := p.Scan(t.Context(), srv.URL, "cand", o)
	if e != nil {
		t.Fatal(e)
	}
	if r := p.Evaluate(scan(t, p, "fixed"), cand, time.Now()); r.Code != 2 || !has(r, "CAT-01", "unknown") {
		t.Error(r.Summary())
	}
}
func TestMandatoryBrowserEvidence(t *testing.T) {
	p := plan(t)
	p.RequireBrowser()
	s := scan(t, p, "fixed")
	if r := p.Evaluate(s, s, time.Now()); r.Code != 2 || r.Unknown != 8 {
		t.Fatal(r.Summary())
	}
	for _, id := range p.Matches["UI-01"] {
		v := s.Pages[id]
		v.UI = "selected"
		s.Pages[id] = v
	}
	if r := p.Evaluate(s, s, time.Now()); r.Code != 0 {
		t.Fatal(r.Summary())
	}
}
func TestSnapshotReplayAndReport(t *testing.T) {
	p := plan(t)
	a, b := scan(t, p, "unchanged"), scan(t, p, "partial")
	now := time.Now().UTC()
	r := p.Evaluate(a, b, now)
	dir := t.TempDir()
	if e := r.Write(dir, "en"); e != nil {
		t.Fatal(e)
	}
	if e := guard.SaveJSON(filepath.Join(dir, "facts.json"), b); e != nil {
		t.Fatal(e)
	}
	var saved guard.Snapshot
	if e := guard.ReadJSON(filepath.Join(dir, "facts.json"), &saved); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(r, p.Evaluate(a, saved, now)) {
		t.Error("replay differs")
	}
	if r2 := p.Evaluate(a, guard.Snapshot{}, now); r2.Code != 3 {
		t.Error("invalid snapshot accepted")
	}
	r.Rows[0].Actual = "</script><script>document.write(1)</script>"
	if e := r.Write(dir, "en"); e != nil {
		t.Fatal(e)
	}
	data, e := os.ReadFile(filepath.Join(dir, "report.html"))
	if e != nil || bytes.Contains(data, []byte(r.Rows[0].Actual)) {
		t.Fatal("unescaped report", e)
	}
	for _, f := range []string{"result.json", "summary.md", "report.html"} {
		if st, e := os.Stat(filepath.Join(dir, f)); e != nil || st.Size() == 0 {
			t.Fatal(f)
		}
	}
}
func TestThresholdAndWaiver(t *testing.T) {
	p := plan(t)
	a, b := scan(t, p, "unchanged"), scan(t, p, "partial")
	p.Policy.Rules[1].Threshold = &guard.Threshold{Count: 1, Percent: 13, Operator: "and"}
	if r := p.Evaluate(a, b, time.Now()); r.Code != 0 {
		t.Error(r.Summary())
	}
	p.Policy.Rules[1].Threshold.Percent = 12
	if r := p.Evaluate(a, b, time.Now()); r.Code != 1 {
		t.Error(r.Summary())
	}
	p.Policy.Exceptions = []guard.Exception{{Rule: "SKU-CAN-01", Case: "sencha-uk-S100", Actual: "/uk/tea/sencha/?sku=S100", Until: "2026-01-02", Owner: "team", Ticket: "T-1", Reason: "test"}}
	now, _ := time.Parse(guard.Day, "2026-01-02")
	if r := p.Evaluate(a, b, now); r.Code != 0 || !has(r, "SKU-CAN-01", "waived") {
		t.Error(r.Summary())
	}
	if r := p.Evaluate(a, b, now.Add(24*time.Hour)); r.Code != 1 {
		t.Error(r.Summary())
	}
}
func TestInvalidPlans(t *testing.T) {
	for _, change := range [][2]string{{"version: 1", "version: 2"}, {"version: 1", "version: 1\nversion: 1"}, {"profile:", "typo:"}, {"required_cases: 20", "required_cases: 19"}, {"SKU-CAN-01", "HTTP-01"}, {"query_has: [sku]", "query_has: [unknown]"}, {"roles: [variant]", "roles: [missing]"}, {"expect: parent", "expect: self"}, {"check: http", "check: http, mode: observe"}, {"inventory: catalog.csv", "inventory: ../file"}} {
		if _, e := guard.Parse(bytes.Replace(storefront.YAML, []byte(change[0]), []byte(change[1]), 1), storefront.CSV); e == nil {
			t.Errorf("accepted %v", change)
		}
	}
	for _, change := range [][2]string{{",sencha-uk,,uk", ",sencha-en,,uk"}, {"sku=S50", "sku=S50&sku=S50"}, {"?sku=S50", "?sku="}, {"sencha-uk-S100,", "sencha-uk-S50,"}, {"sencha-uk,,uk", "invalid,,uk"}} {
		if _, e := guard.Parse(storefront.YAML, bytes.Replace(storefront.CSV, []byte(change[0]), []byte(change[1]), 1)); e == nil {
			t.Error(change)
		}
	}
}
func TestTransportBoundaries(t *testing.T) {
	p := plan(t)
	o := options()
	if _, err := p.Scan(t.Context(), "https://shop.example", "prod", o); err == nil {
		t.Fatal("loopback scope escaped")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	a, err := p.Scan(ctx, "http://127.0.0.1:1", "prod", o)
	if err != nil || a.Requests != 0 {
		t.Fatal(err, a.Requests)
	}
	if r := p.Evaluate(a, a, time.Now()); r.Code == 0 {
		t.Fatal("cancelled scan passed")
	}
}

func TestCanonicalCycleExplained(t *testing.T) {
	p := plan(t)
	base, after := scan(t, p, "fixed"), scan(t, p, "fixed")
	page := after.Pages["sencha-uk"]
	page.Canonical = []string{"sencha-uk-S100"}
	after.Pages["sencha-uk"] = page
	r := p.Evaluate(base, after, time.Now())
	for _, row := range r.Rows {
		if row.Case == "sencha-uk" && row.Rule == "SELF-01" && row.Decision == "block" && strings.Contains(row.Evidence, "cycle") {
			return
		}
	}
	t.Fatal("missing evidence for cyclic canonical")
}
func TestRetryAndNoRedirectFollow(t *testing.T) {
	p := plan(t)
	var retries, external atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { external.Add(1) }))
	defer target.Close()
	store := fixture.Store(p, "fixed", "live")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Release-ID", "live")
		if r.URL.Path == "/old/" {
			http.Redirect(w, r, target.URL, http.StatusMovedPermanently)
			return
		}
		if r.URL.Path == "/uk/gift/" && retries.Add(1) == 1 {
			w.WriteHeader(503)
			return
		}
		store.ServeHTTP(w, r)
	}))
	defer srv.Close()
	o := options()
	o.Retries = 1
	s, e := p.Scan(t.Context(), srv.URL, "live", o)
	if e != nil {
		t.Fatal(e)
	}
	if retries.Load() != 2 || external.Load() != 0 || s.Pages["gift-uk"].Status != 200 || s.Pages["legacy"].Status != 301 {
		t.Fatal(s.Pages)
	}
	data, _ := json.Marshal(s)
	if bytes.Contains(data, []byte(target.URL)) {
		t.Fatal("unexpected origin stored")
	}
}
