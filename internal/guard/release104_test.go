package guard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestForeignContentEndsHead(t *testing.T) {
	p := singlePage(t, "/", "")
	const link = `<link rel="canonical" href="https://shop.example/"><link rel="alternate" hreflang="en" href="https://shop.example/">`
	for _, tc := range []struct {
		prefix string
		inHead bool
	}{
		{"<svg></svg>", false}, {"<svg/>", false}, {"<math><mi>x</mi></math>", false},
		{"<template><svg/></template>", true}, {"<template><math></math></template>", true},
		{"<title>Heading</title>", true}, {"</body>", false}, {"</html>", false}, {"</br>", false},
	} {
		t.Run(tc.prefix, func(t *testing.T) {
			var f Facts
			p.extract(&f, p.ByID["p"], http.Header{"Content-Type": {"text/html"}}, []byte("<html><head>"+tc.prefix+link+"</head></html>"), "", false)
			if (len(f.Canonical) == 1) != tc.inHead || (len(f.Alternates) == 1) != tc.inHead {
				t.Fatalf("head state wrong: %+v", f)
			}
		})
	}
}

func TestRedirectWaiverUsesDestination(t *testing.T) {
	data := CSVHeader + "\nold,old,/old,301,,target,,,,,,,\ntarget,page,/target,200,,,,,,,,,\nred,page,/search?color=private-red,200,,,,,,,,,\nblue,page,/search?color=private-blue,200,,,,,,,,,\n"
	p, err := Parse([]byte(strings.Replace(auditPolicy, "cases: 1", "cases: 4", 1)), []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	snap := func(id string) Snapshot {
		s := Snapshot{Schema: 1, Build: "v", PlanHash: p.Hash, Verified: true, Pages: map[string]Facts{}}
		for _, c := range p.Cases {
			s.Pages[c.ID] = Facts{Status: 200, HTML: true}
		}
		s.Pages["old"] = Facts{Status: 301, Location: id}
		return s
	}
	now := time.Now()
	red, blue := snap("red"), snap("blue")
	waiver := p.Evaluate(red, red, now).Rows[0].Actual
	p.Policy.Exceptions = []Exception{{Rule: "HTTP", Case: "old", Actual: waiver, Until: "2099-12-31"}}
	if got := p.Evaluate(red, red, now); got.Code != 0 || got.Rows[0].Decision != "waived" {
		t.Fatal(got.Summary())
	}
	got := p.Evaluate(red, blue, now)
	if got.Code != 1 || got.Rows[0].Change != "regression" || got.Rows[0].Actual == waiver {
		t.Fatalf("%+v", got.Rows[0])
	}
	b, _ := json.Marshal(got)
	if strings.Contains(string(b), "private-") {
		t.Fatal("redacted parameters leaked")
	}
}

func TestSitemapEvidenceAndCompleteness(t *testing.T) {
	p := singlePage(t, "/", "  - {id: MAP, check: sitemap, expect: clean, mode: no_regression}\nsitemaps: [/first.xml, /next.xml]\n")
	fetch := func(first, other string) Snapshot {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Release-ID", "v")
			switch r.URL.Path {
			case "/robots.txt":
				fmt.Fprintln(w, "User-agent: *\nAllow: /")
			case "/first.xml", "/next.xml":
				items := first
				if r.URL.Path == "/next.xml" {
					items = other
				}
				if items == "403" {
					w.WriteHeader(403)
					return
				}
				fmt.Fprintf(w, `<urlset xmlns="%s"><url><loc>https://shop.example/</loc></url>`, sitemapNS)
				for _, sku := range strings.Fields(items) {
					fmt.Fprintf(w, "<url><loc>https://shop.example/?sku=private-%s</loc></url>", sku)
				}
				fmt.Fprint(w, "</urlset>")
			default:
				fmt.Fprint(w, "<html></html>")
			}
		}))
		defer srv.Close()
		o := Defaults()
		o.Local = true
		o.RPS = 500
		o.Retries = 0
		s, err := p.Scan(t.Context(), srv.URL, "v", o)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	now := time.Now()
	original := fetch("A B", "")
	current := p.Evaluate(original, original, now)
	if current.Code != 0 || current.Rows[1].Decision != "warning" {
		t.Fatal(current.Summary())
	}
	p.Policy.Exceptions = []Exception{{Rule: "MAP", Case: "p", Actual: current.Rows[1].Actual, Until: "2099-12-31"}}
	if r := p.Evaluate(original, fetch("B A", ""), now); r.Code != 0 || r.Rows[1].Decision != "waived" {
		t.Fatal(r.Summary())
	}
	for _, tc := range [][2]string{{"A B C", ""}, {"A C", ""}, {"A B B", ""}, {"A", "B"}} {
		s := fetch(tc[0], tc[1])
		r := p.Evaluate(original, s, now)
		if r.Code != 1 || r.Rows[1].Change != "regression" {
			t.Errorf("%v: %+v", tc, r.Rows[1])
		}
		data, _ := json.Marshal([]any{s, r})
		if strings.Contains(string(data), "private-") {
			t.Fatal("sitemap evidence leaked")
		}
	}
	partial := fetch("A B", "403")
	for _, mode := range []string{"no_regression", "require"} {
		p.Policy.Rules[1].Mode = mode
		if r := p.Evaluate(original, partial, now); r.Code != 2 || r.Rows[1].Decision != "unknown" {
			t.Errorf("waiver hid incomplete data: %+v", r.Rows[1])
		}
	}
	p.Policy.Exceptions = nil
	if r := p.Evaluate(original, partial, now); r.Code != 1 {
		t.Fatal("confirmed blocker lost", r.Summary())
	}
	p.Policy.Rules[1].Threshold = &Threshold{Count: 2, Percent: 100, Operator: "and"}
	if r := p.Evaluate(original, partial, now); r.Code != 2 {
		t.Fatal("threshold hid missing data", r.Summary())
	}
	p.Policy.Rules[1].Mode = "observe"
	if r := p.Evaluate(original, partial, now); r.Code != 0 {
		t.Fatal("advisory map blocked release", r.Summary())
	}
}

func TestErrorKeepsReceivedCounts(t *testing.T) {
	p := singlePage(t, "/", "")
	s := Snapshot{Schema: 1, PlanHash: p.Hash, Build: "v", Verified: true, Pages: map[string]Facts{"p": {Status: 200}}}
	other := s
	other.Fatal = "browser received a different build"
	for _, candidateBroken := range []bool{true, false} {
		a, b := s, other
		if !candidateBroken {
			a, b = b, a
		}
		r := p.Evaluate(a, b, time.Now())
		if r.Code != 3 || r.Verified || r.BaselineVerified != candidateBroken || r.CandidateVerified == candidateBroken || r.Received != 1 || r.BaselineReceived != 1 || len(r.Rows) != 0 {
			t.Fatal(r.Summary())
		}
	}
}

func TestUnverifiedEvidenceCannotBeReused(t *testing.T) {
	p := singlePage(t, "/", "")
	r := Rule{Check: "variant_ui"}
	for _, v := range []string{"wrong price", "wrong SKU [evidence abc]", "selected [evidence invalid]"} {
		s := Snapshot{Pages: map[string]Facts{"p": {HTML: true, Status: 200, UI: v}}}
		if got := p.observe(s, r, p.ByID["p"]); got.state != "unknown" {
			t.Fatal(got)
		}
	}
}

func TestEscapedCanonicalWaiverUsesDestination(t *testing.T) {
	data := CSVHeader + "\np,page,/,200,,,,,,,,,\nfirst,page,/shop?sku=A,200,,,,,,,,,\nsecond,page,/shop?sku=%41,200,,,,,,,,,\n"
	p, err := Parse([]byte(strings.Replace(auditPolicy, "cases: 1", "cases: 3", 1)), []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	get := func(ref string) string {
		state, actual := p.canon(Facts{Canonical: []string{ref}}, p.ByID["p"])
		if state != "fail" {
			t.Fatal("expected mismatch")
		}
		return actual
	}
	if get("first") == get("second") {
		t.Fatal("distinct canonical URLs have the same waiver key")
	}
}

func TestPartialMapDoesNotInventRegression(t *testing.T) {
	p := singlePage(t, "/", "  - {id: MAP, check: sitemap, expect: clean, mode: no_regression}\nsitemaps: [/one.xml, /two.xml]\n")
	before := Snapshot{Schema: 1, Build: "live", PlanHash: p.Hash, Verified: true, Pages: map[string]Facts{"p": {Status: 200, HTML: true}},
		Sitemap: MapFacts{Complete: true, Files: 2, SKUCount: 2, SKUHash: "previous"}}
	after := before
	after.Sitemap = MapFacts{Unavailable: true, Files: 2, SKUCount: 1, SKUHash: "remaining"}
	got := p.Evaluate(before, after, time.Now())
	if got.Code != 2 || got.Regressions != 0 || got.Rows[1].Decision != "unknown" {
		t.Fatalf("partial data counted as regression: %+v", got.Rows[1])
	}
}
