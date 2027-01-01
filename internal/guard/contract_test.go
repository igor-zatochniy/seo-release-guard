package guard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A catalog ID can survive a URL migration. Reusing the previous exception
// must require the same destinations, including those hidden in the report.
func TestWaiverAfterCatalogChange(t *testing.T) {
	const home = "https://shop.example/"
	const canonical = `<link rel="canonical" href="` + home + `">`
	const en = `<link rel="alternate" hreflang="en" href="` + home + `">`
	const uk = `<link rel="alternate" hreflang="uk" href="` + home + `uk/">`
	const canRule = "canonical, expect: self"
	const langRule = "hreflang, expect: cluster"
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ name, rule, source, other, header string }{
		{"second canonical", canRule, canonical + `<link rel="canonical" href="TARGET">`, "", ""},
		{"conflicting header", canRule, canonical, "", `<TARGET>; rel=canonical`},
		{"only header", canRule, "", "", `<TARGET>; rel=canonical`},
		{"wrong alternate", langRule, en + `<link rel="alternate" hreflang="uk" href="TARGET">`, en + uk, ""},
		{"wrong return", langRule, en + uk, uk + `<link rel="alternate" hreflang="en" href="TARGET">`, ""},
		{"conflicting alternate", langRule, en + uk + `<link rel="alternate" hreflang="uk" href="TARGET">`, en + uk, ""},
		{"invalid alternate", langRule, en + uk + `<link rel="alternate" hreflang="bad!" href="TARGET">`, en + uk, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(color, unrelated, waiver string) Row {
				t.Helper()
				path := "/offer?color=private-" + color
				csv := CSVHeader + "\np,parent,/,200,,,en,pair,,,,,\nu,other,/uk/,200,,,uk,pair,,,,,\nw,other," + path + ",200,,,,,,,,,\nx,other," + unrelated + ",200,,,,,,,,,\n"
				policy := strings.Replace(auditPolicy, "cases: 1", "cases: 4", 1) + "  - {id: RULE, roles: [parent], check: " + tc.rule + "}\n"
				if waiver != "" {
					policy += fmt.Sprintf("exceptions:\n  - {rule: RULE, case: p, actual: %q, owner: qa, reason: known, ticket: T-1, until: \"2026-01-02\"}\n", waiver)
				}
				p, err := Parse([]byte(policy), []byte(csv))
				if err != nil {
					t.Fatal(err)
				}
				target := func(s string) string { return strings.ReplaceAll(s, "TARGET", p.Policy.PublicOrigin+path) }
				s := parsedSnapshot(t, p, map[string]string{"u": target(tc.other)})
				f := Facts{Status: 200}
				h := http.Header{"Content-Type": {"text/html; charset=utf-8"}}
				if tc.header != "" {
					h.Set("Link", target(tc.header))
				}
				p.extract(&f, p.ByID["p"], h, []byte("<head>"+target(tc.source)+"</head>"), "", false)
				s.Pages["p"] = f
				result := p.Evaluate(s, s, now)
				data, _ := json.Marshal([]any{s, result})
				if strings.Contains(string(data), "private-") {
					t.Fatal("raw target exposed")
				}
				return result.Rows[len(result.Rows)-1]
			}
			initial := check("red", "/unused", "")
			if initial.Decision != "block" {
				t.Fatal(initial)
			}
			if row := check("red", "/unrelated", initial.Actual); row.Decision != "waived" {
				t.Errorf("unrelated edit lost exception: %+v", row)
			}
			if row := check("blue", "/unused", initial.Actual); row.Decision != "block" || row.Actual == initial.Actual {
				t.Errorf("changed target kept exception: %+v", row)
			}
		})
	}
}

func TestWarningWithMandatoryEvidence(t *testing.T) {
	const rule = "  - {id: PRODUCT, check: product, expect: main, severity: warning"
	const good = `<script type="application/ld+json">{"@type":"Product","productID":"p1"}</script>`
	const partial = `<script type="application/ld+json">{"@type":"Product"}</script>`
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		fields string
		code   int
	}{
		{"", 0}, {", on_unknown: report", 0}, {", mode: observe", 0},
		{", on_unknown: stop", 2}, {", mode: no_regression, on_unknown: stop", 2},
	} {
		p := singlePage(t, "/", rule+tc.fields+"}\n")
		page := func(tags string) Snapshot {
			return parsedSnapshot(t, p, map[string]string{"p": tags})
		}
		base, unknown := page(good), page(partial)
		for _, pair := range [][2]Snapshot{{base, unknown}, {unknown, base}, {unknown, unknown}} {
			if r := p.Evaluate(pair[0], pair[1], now); r.Code != tc.code {
				t.Errorf("%s: got %d, want %d: %+v", tc.fields, r.Code, tc.code, r.Rows[1])
			}
		}
		if r := p.Evaluate(base, page(""), now); r.Code != 0 || r.Warnings != 1 {
			t.Errorf("known violation should remain advisory: %s", r.Summary())
		}
		p.Policy.Exceptions = []Exception{{Rule: "HTTP", Case: "p", Actual: "404", Until: "2099-01-01"}}
		gone := page("")
		gone.Pages["p"] = Facts{Status: 404}
		if r := p.Evaluate(base, gone, now); r.Code != tc.code {
			t.Errorf("waived dependency, %s: %s", tc.fields, r.Summary())
		}
	}
	csv := CSVHeader + "\np,parent,/,200,,,,,p1,,,,\n"
	if _, err := Parse([]byte(auditPolicy+rule+", mode: observe, on_unknown: stop}\n"), []byte(csv)); err == nil {
		t.Fatal("accepted conflicting observe and stop settings")
	}
}

func TestReachablePolicyThreshold(t *testing.T) {
	csv := CSVHeader + "\np,parent,/p/,200,,,,,,,,,\nq,parent,/q/,200,,,,,,,,,\n"
	policy := strings.Replace(auditPolicy, "cases: 1", "cases: 2", 1)
	const sample = "sampling: {seed: demo, per_locale: {parent: 1}}\n"
	for _, tc := range []struct {
		op, extra string
		count     int
		valid     bool
	}{
		{"and", "", 2, true}, {"and", "", 3, false}, {"or", "", 3, true},
		{"and", sample, 2, false}, {"or", sample, 2, true},
		{"and", strings.Replace(sample, "seed:", "pinned: [p,q], seed:", 1), 2, true},
	} {
		rule := fmt.Sprintf("  - {id: CAN, check: canonical, expect: self, threshold: {count: %d, percent: 100, operator: %s}}\n", tc.count, tc.op)
		_, err := Parse([]byte(policy+rule+tc.extra), []byte(csv))
		if (err == nil) != tc.valid {
			t.Errorf("%+v: %v", tc, err)
		}
	}
}

func TestPolicyRejectsBlankWaiverAndDuplicateSitemap(t *testing.T) {
	const csv = CSVHeader + "\np,parent,/,200,,,,,,,,,\n"
	const waiver = `exceptions:
  - {rule: HTTP, case: p, actual: "404", reason: reviewed, owner: team, ticket: T-1, until: "2099-01-01"}
`
	if _, err := Parse([]byte(auditPolicy+waiver), []byte(csv)); err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{`"404"`, "reviewed", "team", "T-1"} {
		if _, err := Parse([]byte(auditPolicy+strings.Replace(waiver, value, `"   "`, 1)), []byte(csv)); err == nil {
			t.Errorf("accepted blank %s", value)
		}
	}
	for _, paths := range []string{"[/a.xml, /a.xml]", "[/café.xml, /caf%c3%a9.xml]"} {
		if _, err := Parse([]byte(auditPolicy+"sitemaps: "+paths+"\n"), []byte(csv)); err == nil {
			t.Errorf("accepted %s", paths)
		}
	}
}

func TestInventoryUsesRequestPaths(t *testing.T) {
	for _, tc := range [][2]string{{"/p{x}", "/p%7Bx%7D"}, {"/x|y", "/x%7Cy"}, {"/a%2fb^c", "/a%2Fb%5Ec"}, {"/x%7Bz%7d?x=a|b", "/x%7Bz%7D?x=a|b"}} {
		p := singlePage(t, tc[0], fmt.Sprintf("  - {id: CAN, check: canonical, expect: self, path_prefix: %q}\n", tc[0]))
		if got := p.ByID["p"].Path; got != tc[1] {
			t.Errorf("got %q, want %q", got, tc[1])
		}
		s := parsedSnapshot(t, p, map[string]string{"p": `<link rel="canonical" href="https://shop.example` + tc[1] + `">`})
		if r := p.Evaluate(s, s, time.Now()); r.Code != 0 {
			t.Error(r.Summary())
		}
		csv := CSVHeader + "\np,parent," + tc[0] + ",200,,,,,,,,,\nq,parent," + tc[1] + ",200,,,,,,,,,\n"
		if _, err := Parse([]byte(strings.Replace(auditPolicy, "cases: 1", "cases: 2", 1)), []byte(csv)); err == nil {
			t.Errorf("duplicate wire URL accepted for %q", tc[0])
		}
	}
}

func TestPartialProductionMapWithKnownSKU(t *testing.T) {
	p := singlePage(t, "/", "  - {id: MAP, check: sitemap, expect: clean, mode: no_regression}\nsitemaps: [/one.xml, /more.xml]\n")
	scan := func(duplicate, sku bool) Snapshot {
		return scanFixture(t, p, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/one.xml":
				path := "/"
				if sku {
					path = "/?sku=A"
				}
				fmt.Fprintf(w, `<urlset xmlns="%s"><url><loc>https://shop.example%s</loc></url></urlset>`, sitemapNS, path)
			case "/more.xml":
				if duplicate {
					fmt.Fprintf(w, `<sitemapindex xmlns="%s"><sitemap><loc>https://shop.example/more.xml</loc></sitemap></sitemapindex>`, sitemapNS)
				} else {
					fmt.Fprintf(w, `<urlset xmlns="%s"><url><loc>https://shop.example/two/</loc></url></urlset>`, sitemapNS)
				}
			default:
				fmt.Fprint(w, "<html></html>")
			}
		})
	}
	base, existing, clean := scan(true, true), scan(false, true), scan(false, false)
	now := time.Now()
	if base.Sitemap.Complete || base.Sitemap.SKUCount != 1 {
		t.Fatal(base.Sitemap)
	}
	for _, s := range []Snapshot{existing, clean} {
		if r := p.Evaluate(base, s, now); r.Code != 2 || r.Unknown != 1 || r.Fixed != 0 {
			t.Errorf("approved incomplete comparison: %+v", r.Rows[1])
		}
	}
	p.Policy.Rules[1].Mode = "require"
	r := p.Evaluate(base, existing, now)
	if r.Code != 1 {
		t.Fatal("confirmed failure lost", r.Summary())
	}
	p.Policy.Exceptions = []Exception{{Rule: "MAP", Case: "p", Actual: r.Rows[1].Actual, Until: "2099-01-01"}}
	if r := p.Evaluate(base, existing, now); r.Code != 2 {
		t.Fatal("waiver hid missing data", r.Summary())
	}
	p.Policy.Rules[1].Mode = "observe"
	if r := p.Evaluate(base, clean, now); r.Code != 0 {
		t.Fatal("advisory check blocked", r.Summary())
	}
}
