package guard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func parsedSnapshot(t *testing.T, p *Plan, pages map[string]string) Snapshot {
	t.Helper()
	s := Snapshot{Schema: 1, PlanHash: p.Hash, Build: "test", Verified: true, Pages: map[string]Facts{}}
	for _, c := range p.Cases {
		f := Facts{Status: 200}
		p.extract(&f, c, http.Header{"Content-Type": {"text/html; charset=utf-8"}}, []byte("<!doctype html><html><head>"+pages[c.ID]+"</html>"), "https://preview.example", false)
		if f.Problem != "" || !f.HTML {
			t.Fatalf("%s: %+v", c.ID, f)
		}
		s.Pages[c.ID] = f
	}
	return s
}

func TestFailureEvidence(t *testing.T) {
	link := func(sku string) string { return `<a href="/item/?sku=` + sku + `">Item</a>` }
	product := func(id, name string) string {
		return fmt.Sprintf(`<script type="application/ld+json">{"@type":"Product","productID":%q,"name":%q}</script>`, id, name)
	}
	group := func(id string) string {
		return fmt.Sprintf(`<script type="application/ld+json">{"@type":"ProductGroup","productGroupID":%q}</script>`, id)
	}
	a, b, c := link("private-A"), link("private-B"), link("private-C")
	for _, tc := range []struct {
		name, check, expect, previous, current string
		changed                                bool
	}{
		{"changed first", "links", "no_sku", a + b, c + b, true},
		{"changed second", "links", "no_sku", a + b, a + c, true},
		{"reordered", "links", "no_sku", a + b, b + a, false},
		{"changed multiplicity", "links", "no_sku", a + b + a, a + b + b, true},
		{"product identity", "product", "main", product("private-B", "Item"), product("private-C", "Item"), true},
		{"same product renamed", "product", "main", product("private-B", "old"), product("private-B", "new"), false},
		{"group identity", "product", "main", group("private-B"), group("private-C"), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := singlePage(t, "/item/", fmt.Sprintf("  - {id: CHECK, check: %s, expect: %s, mode: no_regression}\n", tc.check, tc.expect))
			makePage := func(s string) Snapshot {
				if tc.check == "links" {
					s = "</head><body>" + s + "</body>"
				}
				return parsedSnapshot(t, p, map[string]string{"p": s})
			}
			prev, next := makePage(tc.previous), makePage(tc.current)
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			r := p.Evaluate(prev, next, now)
			row := r.Rows[1]
			if tc.changed && (r.Code != 1 || r.Regressions != 1 || row.Change != "regression" || row.Actual == row.Before) {
				t.Fatalf("missed change: %+v", row)
			}
			if !tc.changed && (r.Code != 0 || r.Warnings != 1 || row.Change != "existing" || row.Actual != row.Before) {
				t.Fatalf("false change: %+v", row)
			}
			data, err := json.Marshal([]any{prev, next, r})
			if err != nil || strings.Contains(string(data), "private-") {
				t.Fatal("raw identity persisted", err)
			}
			p.Policy.Exceptions = []Exception{{Rule: "CHECK", Case: "p", Actual: row.Before, Until: "2026-01-02"}}
			waived := p.Evaluate(prev, next, now)
			if (waived.Rows[1].Decision == "waived") == tc.changed {
				t.Fatal("waiver identity mismatch", waived.Rows[1])
			}
		})
	}
}

func TestSelectedSKUFailureEvidence(t *testing.T) {
	parse := func(a, b string) string {
		var s productScan
		s.collect([]byte(fmt.Sprintf(`{"@type":"ProductGroup","productGroupID":"p1","hasVariant":[{"@type":"Product","sku":%q},{"@type":"Product","sku":%q}]}`, a, b)))
		status, key := s.result(Case{Product: "p1", SKU: "expected"})
		if status != "different product" || key == "" {
			t.Fatal(status, key)
		}
		return key
	}
	if parse("A", "B") != parse("B", "A") || parse("A", "B") == parse("A", "C") {
		t.Fatal("incorrect group evidence")
	}
}

func TestHreflangReturnEvidence(t *testing.T) {
	policy := strings.Replace(auditPolicy, "cases: 1", "cases: 2", 1) + "  - {id: LANG, check: hreflang, roles: [parent], expect: cluster, mode: no_regression}\n"
	catalog := CSVHeader + "\np,parent,/item/,200,,,en,group,p1,,,,\nu,alternate,/uk/,200,,,uk,group,p1,,,,\n"
	p, err := Parse([]byte(policy), []byte(catalog))
	if err != nil {
		t.Fatal(err)
	}
	link := func(language, target string) string {
		return fmt.Sprintf(`<link rel="alternate" hreflang="%s" href="https://shop.example%s">`, language, target)
	}
	en, uk, bad, other := link("en", "/item/"), link("uk", "/uk/"), link("en", "/old/"), link("en", "/new/")
	compare := func(before, after string) Result {
		snap := func(tags string) Snapshot {
			return parsedSnapshot(t, p, map[string]string{"p": en + uk, "u": uk + tags})
		}
		return p.Evaluate(snap(before), snap(after), time.Now())
	}
	for _, tc := range []struct {
		name, a, b string
		code       int
	}{
		{"duplicate identical", en, en + en, 0},
		{"correct last", en, bad + en, 1},
		{"wrong last", en, en + bad, 1},
		{"third link", en, bad + en + en, 1},
		{"other language", en, en + link("fr", "/a/") + link("fr", "/b/"), 0},
		{"changed wrong return", bad, other, 1},
		{"same conflict reordered", en + bad, bad + en, 0},
		{"changed conflict", en + bad, en + other, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if r := compare(tc.a, tc.b); r.Code != tc.code {
				t.Fatal(r.Summary())
			}
		})
	}
}

func TestDocumentRelativeEntity(t *testing.T) {
	p := singlePage(t, "/item/", "  - {id: MAIN, check: product, expect: main}\n")
	for _, tc := range []struct{ name, base, ref, expected string }{
		{"empty", "", "", "https://shop.example/item/"},
		{"dot", "", "./", "https://shop.example/item/"},
		{"declared base", `<base href="/catalog/">`, "", "https://shop.example/catalog/"},
		{"fragment", `<base href="/catalog/">`, "#product", "https://shop.example/catalog/#product"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := tc.base + fmt.Sprintf(`<script type="application/ld+json">{"@graph":[{"@type":"WebPage","@id":"https://shop.example/item/#page","mainEntity":{"@id":%q}},{"@type":"Product","@id":%q,"productID":"p1"},{"@type":"Product","productID":"wrong"}]}</script>`, tc.ref, tc.expected)
			s := parsedSnapshot(t, p, map[string]string{"p": doc})
			if r := p.Evaluate(s, s, time.Now()); r.Code != 0 {
				t.Fatal(r.Summary())
			}
		})
	}
}
