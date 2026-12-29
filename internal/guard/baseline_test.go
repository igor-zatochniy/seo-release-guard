package guard

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestProductionEvidenceRequired(t *testing.T) {
	csv := CSVHeader + "\np,parent,/item/,200,,,uk,,p1,,,,\nq,parent,/other/,200,,,uk,,p2,,,,\n"
	p, err := Parse([]byte(strings.Replace(auditPolicy, "cases: 1", "cases: 2", 1)), []byte(csv))
	if err != nil {
		t.Fatal(err)
	}
	scan := func(build, failPath string, status int) Snapshot {
		t.Helper()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Release-ID", build)
			if r.URL.Path == failPath {
				w.WriteHeader(status)
				return
			}
			if r.URL.Path == "/robots.txt" {
				fmt.Fprintln(w, "User-agent: *\nAllow: /")
				return
			}
			fmt.Fprint(w, "<html></html>")
		}))
		defer server.Close()
		o := Defaults()
		o.Local, o.RPS, o.Retries = true, 500, 0
		s, e := p.Scan(t.Context(), server.URL, build, o)
		if e != nil {
			t.Fatal(e)
		}
		return s
	}
	candidate := scan("new", "", 0)
	now := time.Now()
	for _, tc := range []struct {
		name, path       string
		status, received int
		verified         bool
	}{
		{"production offline", "/robots.txt", 401, 0, false},
		{"one forbidden", "/other/", 403, 1, true},
		{"rate limited", "/item/", 429, 1, true},
		{"timeout", "/item/", 408, 1, true},
		{"service unavailable", "/item/", 503, 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline := scan("live", tc.path, tc.status)
			r := p.Evaluate(baseline, candidate, now)
			if r.Code != 2 || r.Verdict != "INCONCLUSIVE" || r.Verified || r.BaselineVerified != tc.verified ||
				!r.CandidateVerified || r.BaselineReceived != tc.received || r.Received != 2 || r.Unknown != 2-tc.received {
				t.Fatal(r.Summary())
			}
		})
	}
	base := scan("live", "/item/", 404)
	if r := p.Evaluate(base, candidate, now); r.Code != 0 || !r.Verified || r.Fixed != 1 {
		t.Fatal(r.Summary())
	}
	base.Verified = false
	if r := p.Evaluate(base, candidate, now); r.Code != 2 || r.Verified || r.Unknown == 0 {
		t.Fatal(r.Summary())
	}
	base.Verified = true
	delete(base.Pages, "q")
	if r := p.Evaluate(base, candidate, now); r.Code != 2 || r.Verified || r.BaselineReceived != 1 {
		t.Fatal(r.Summary())
	}
	bad := scan("next", "/item/", 500)
	if r := p.Evaluate(base, bad, now); r.Code != 1 || r.Blockers != 1 || r.Unknown != 1 {
		t.Fatal(r.Summary())
	}
}

func TestPartialProductionSitemapCannotApprove(t *testing.T) {
	p := singlePage(t, "/item/", "")
	p.Policy.Sitemaps = []string{"/one.xml", "/two.xml"}
	p.Policy.Rules = append(p.Policy.Rules, Rule{ID: "MAP", Check: "sitemap", Expect: "present", Mode: "require", Severity: "critical"})
	p.Matches["MAP"] = []string{"p"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Release-ID", "live")
		switch r.URL.Path {
		case "/robots.txt":
			fmt.Fprintln(w, "User-agent: *\nAllow: /")
		case "/one.xml":
			fmt.Fprint(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://shop.example/item/</loc></url></urlset>`)
		case "/two.xml":
			w.WriteHeader(503)
		default:
			fmt.Fprint(w, "<html></html>")
		}
	}))
	defer srv.Close()
	o := Defaults()
	o.Local, o.RPS, o.Retries = true, 500, 0
	base, err := p.Scan(t.Context(), srv.URL, "live", o)
	if err != nil || !base.Sitemap.Listed["p"] || !base.Sitemap.Unavailable {
		t.Fatal(err, base.Sitemap)
	}
	after := base
	after.Sitemap = MapFacts{Complete: true, Listed: map[string]bool{"p": true}}
	if r := p.Evaluate(base, after, time.Now()); r.Code != 2 || r.Unknown != 1 {
		t.Fatal(r.Summary())
	}
}

func TestMissingMandatoryEvidenceSurvivesThresholdAndWaiver(t *testing.T) {
	p := singlePage(t, "/item/", "  - {id: CAN, check: canonical, expect: self}\n")
	snap := func(f Facts) Snapshot {
		return Snapshot{Schema: 1, Build: "v1", Verified: true, PlanHash: p.Hash, Pages: map[string]Facts{"p": f}}
	}
	base := snap(Facts{Status: 200, HTML: true, CanonUnknown: true})
	candidate := snap(Facts{Status: 200, HTML: true})
	now := time.Now()
	if r := p.Evaluate(base, candidate, now); r.Code != 1 {
		t.Fatal(r.Summary())
	}
	p.Policy.Rules[1].Threshold = &Threshold{Count: 2, Percent: 100, Operator: "and"}
	if r := p.Evaluate(base, candidate, now); r.Code != 2 {
		t.Fatal(r.Summary())
	}
	p.Policy.Rules[1].Threshold = nil
	p.Policy.Exceptions = []Exception{{Rule: "CAN", Case: "p", Until: "2099-01-01", Actual: "missing HTML canonical"}}
	if r := p.Evaluate(base, candidate, now); r.Code != 2 {
		t.Fatal(r.Summary())
	}
	p.Policy.Rules[1].Mode = "observe"
	if r := p.Evaluate(base, candidate, now); r.Code != 0 {
		t.Fatal(r.Summary())
	}
}
