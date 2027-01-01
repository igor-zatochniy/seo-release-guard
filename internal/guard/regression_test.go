package guard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"
)

const auditPolicy = `version: 1
profile: test
inventory: catalog.csv
public_origin: https://shop.example
build_header: X-Release-ID
required_cases: 1
rules:
  - {id: HTTP, check: http}
`

func singlePage(t *testing.T, path, extraRules string) *Plan {
	t.Helper()
	csv := CSVHeader + "\np,parent," + path + ",200,,,uk,,p1,,,,\n"
	p, err := Parse([]byte(auditPolicy+extraRules), []byte(csv))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestCanonicalEvidenceIdentity(t *testing.T) {
	p := singlePage(t, "/item/", "  - {id: CAN, check: canonical, expect: self, mode: no_regression}\n")
	snapshot := func(html, headers []string) Snapshot {
		h := http.Header{"Content-Type": {"text/html; charset=utf-8"}}
		for _, value := range headers {
			h.Add("Link", "<"+value+`>; rel="canonical"`)
		}
		body := "<head>"
		for _, value := range html {
			body += `<link rel="canonical" href="` + value + `">`
		}
		f := Facts{Status: 200}
		p.extract(&f, p.ByID["p"], h, []byte(body+"</head>"), "", false)
		return Snapshot{Schema: 1, PlanHash: p.Hash, Build: "v1", Verified: true, Pages: map[string]Facts{"p": f}}
	}
	const self = "https://shop.example/item/"
	const a = "https://elsewhere.example/a/?token=private-a"
	const b = "https://elsewhere.example/b/?token=private-b"
	for _, tc := range []struct {
		name      string
		old, next Snapshot
	}{
		{"second link", snapshot([]string{self, a}, nil), snapshot([]string{self, b}, nil)},
		{"external path", snapshot([]string{a}, nil), snapshot([]string{b}, nil)},
		{"external query", snapshot([]string{a}, nil), snapshot([]string{strings.ReplaceAll(a, "private-a", "private-b")}, nil)},
		{"second header", snapshot([]string{self}, []string{a, a}), snapshot([]string{self}, []string{a, b})},
		{"http plus html", snapshot([]string{a}, nil), snapshot([]string{a}, []string{self})},
		{"relative path", snapshot([]string{"/a/"}, nil), snapshot([]string{"/b/"}, nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p.Policy.Exceptions = nil
			now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
			prev := p.Evaluate(tc.old, tc.old, now)
			if prev.Code != 0 || prev.Warnings != 1 || prev.Rows[1].Change != "existing" {
				t.Fatal(prev.Summary())
			}
			p.Policy.Exceptions = []Exception{{Rule: "CAN", Case: "p", Actual: prev.Rows[1].Actual, Until: "2026-01-02"}}
			got := p.Evaluate(tc.old, tc.next, now)
			if got.Code != 1 || got.Regressions != 1 || got.Rows[1].Decision != "block" || got.Rows[1].Before == got.Rows[1].Actual {
				t.Fatalf("changed violation escaped through a waiver: %+v", got.Rows[1])
			}
			b, _ := json.Marshal([]any{tc.old, tc.next, got})
			if strings.Contains(string(b), "private-") || strings.Contains(string(b), "elsewhere.example") {
				t.Fatal("unlisted URL exposed")
			}
		})
	}
	p.Policy.Exceptions = nil
	incomplete := snapshot([]string{self}, []string{a})
	f := incomplete.Pages["p"]
	f.CanonUnknown = true
	incomplete.Pages["p"] = f
	if r := p.Evaluate(incomplete, incomplete, time.Now()); r.Code != 2 {
		t.Fatal(r.Summary())
	}
}

func TestUnicodeRequestIdentity(t *testing.T) {
	const path = "/чай/"
	const escaped = "/%D1%87%D0%B0%D0%B9/"
	const rules = "  - {id: CAN, check: canonical, expect: self, path_prefix: /чай/}\n"
	for _, raw := range []string{path, escaped, strings.ToLower(escaped)} {
		p := singlePage(t, raw, rules)
		if p.ByID["p"].Path != escaped || p.Display(escaped) != escaped {
			t.Fatalf("wrong wire path: %s", p.ByID["p"].Path)
		}
		base, _ := url.Parse(p.Policy.PublicOrigin)
		for _, v := range []string{path, escaped, strings.ToLower(escaped)} {
			if p.ref(base, p.Policy.PublicOrigin+v, true) != "p" {
				t.Errorf("missed %s", v)
			}
		}
	}
	const mix = "/чай/x%2Fy/%252F?sku=A&sort=1"
	p := singlePage(t, mix, "")
	base, _ := url.Parse(p.Policy.PublicOrigin)
	if p.ref(base, mix, false) != "p" {
		t.Fatal("combined escaped and literal segments lost")
	}
	for _, other := range []string{strings.Replace(mix, "%2F", "/", 1), strings.Replace(mix, "%252F", "%2F", 1), strings.Replace(mix, "sku=A&sort=1", "sort=1&sku=A", 1)} {
		if p.ref(base, other, false) == "p" {
			t.Errorf("distinct path collapsed: %q", other)
		}
	}
	csv := CSVHeader + "\np,parent," + path + ",200,,,uk,,p1,,,,\nq,parent," + escaped + ",200,,,uk,,p2,,,,\n"
	if _, err := Parse([]byte(strings.Replace(auditPolicy, "cases: 1", "cases: 2", 1)), []byte(csv)); err == nil {
		t.Fatal("duplicate normalized path accepted")
	}
}

func FuzzWireURL(f *testing.F) {
	for _, s := range []string{"/", "/чай/x%2fy", "/%d1%87/?sku=V1&metric=%2f", "/a?q=чай", "/%252f/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !validPath(s) {
			return
		}
		encoded := wireURL(s)
		if wireURL(encoded) != encoded {
			t.Fatalf("normalization not idempotent for %q", s)
		}
		a, _ := url.ParseRequestURI(s)
		b, err := url.ParseRequestURI(encoded)
		if err != nil || a.Path != b.Path || !reflect.DeepEqual(a.Query(), b.Query()) {
			t.Fatalf("request changed from %q to %q", s, encoded)
		}
	})
}

func TestUTF8BOM(t *testing.T) {
	p := singlePage(t, "/item/", "")
	const link = `<link rel="canonical" href="https://shop.example/item/">`
	for _, tc := range []struct{ body, want string }{
		{"\ufeff<!doctype html><head>" + link + "</head>", "pass"},
		{"\ufeff<body>" + link, "fail"},
		{"<head>\ufeff" + link, "fail"},
	} {
		var f Facts
		p.extract(&f, p.ByID["p"], http.Header{"Content-Type": {"text/html"}}, []byte(tc.body), "", false)
		if got, _ := p.canon(f, p.ByID["p"]); got != tc.want {
			t.Fatalf("%q: %+v", tc.body, f)
		}
	}
}

func TestStableSharedDependency(t *testing.T) {
	raw := strings.Replace(auditPolicy, "cases: 1", "cases: 4", 1) + "sampling: {seed: stable, per_locale: {parent: 1, variant: 1, redirect: 1}}\n"
	csv := CSVHeader + `
p,parent,/p/,200,,,uk,,p,,,,
q,parent,/q/,200,,,uk,,q,,,,
variant,variant,/q/?sku=S1,200,q,,uk,,q,S1,,,
redirect,redirect,/old/,301,,q,uk,,,,,,
`
	var first *Plan
	for range 64 {
		p, err := Parse([]byte(raw), []byte(csv))
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Cases) != 4 || p.SelectedBy["q"] != "redirect target" {
			t.Fatal(p.SelectedBy)
		}
		if first == nil {
			first = p
		}
		if p.Hash != first.Hash || !reflect.DeepEqual(p.SelectedBy, first.SelectedBy) {
			t.Fatal("unstable plan")
		}
	}
	hash := first.Hash
	first.SelectedBy["q"] = "canonical target"
	first.refreshHash()
	if first.Hash != hash {
		t.Fatal("description changed plan identity")
	}
	first.Policy.Rules[0].Mode = "observe"
	first.refreshHash()
	if first.Hash == hash {
		t.Fatal("policy change did not invalidate the plan")
	}
}

func TestSitemapLocationContent(t *testing.T) {
	const item = "https://shop.example/%D1%87%D0%B0%D0%B9/"
	const start = `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`
	const index = `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`
	const good = start + "<url><loc><![CDATA[" + item + "]]></loc></url></urlset>"
	for _, tc := range []struct {
		name, xml string
		valid     bool
		requests  int64
	}{
		{"CDATA", good, true, 3},
		{"leading BOM", "\uFEFF" + good, true, 3},
		{"uppercase host", strings.Replace(good, "shop.example", "SHOP.EXAMPLE", 1), true, 3},
		{"default port", strings.Replace(good, "shop.example", "shop.example:443", 1), true, 3},
		{"different port", strings.Replace(good, "shop.example", "shop.example:8443", 1), false, 3},
		{"foreign host", strings.Replace(good, "shop.example", "elsewhere.example", 1), false, 3},
		{"empty fragment", strings.Replace(good, item, item+"#", 1), false, 3},
		{"no namespace", "<urlset><url><loc>" + item + "</loc></url></urlset>", false, 3},
		{"foreign root", strings.Replace(good, sitemapNS, "urn:unrelated", 1), false, 3},
		{"foreign entry", start + `<e:url xmlns:e="urn:other"><loc>` + item + "</loc></e:url></urlset>", false, 3},
		{"namespaced prefix", `<s:urlset xmlns:s="http://www.sitemaps.org/schemas/sitemap/0.9"><s:url><s:loc>` + item + "</s:loc></s:url></s:urlset>", true, 3},
		{"container text", strings.Replace(good, "<url>", "text<url>", 1), false, 3},
		{"container unicode text", strings.Replace(good, "<url>", "&#xa0;<url>", 1), false, 3},
		{"location unicode prefix", strings.Replace(good, "<loc>", "<loc>&#x2003;", 1), false, 3},
		{"location XML spaces", strings.Replace(good, item, "\t "+item+"\n", 1), true, 3},
		{"trailing entry text", strings.Replace(good, "</url>", "text</url>", 1), false, 3},
		{"duplicate location", strings.Replace(good, "</url>", "<loc>"+item+"</loc></url>", 1), false, 3},
		{"unknown field", strings.Replace(good, "</url>", "<other/></url>", 1), false, 3},
		{"nested entry", strings.Replace(good, "</url>", "<url><loc>"+item+"</loc></url></url>", 1), false, 3},
		{"valid metadata", strings.Replace(good, "</url>", "<lastmod>2026-01-02</lastmod><priority>0.5</priority></url>", 1), true, 3},
		{"nested metadata", strings.Replace(good, "</url>", "<lastmod><loc/></lastmod></url>", 1), false, 3},
		{"raw Unicode", start + "<url><loc>https://shop.example/чай/</loc></url></urlset>", true, 3},
		{"child element", start + "<url><loc>" + item + "<invalid/></loc></url></urlset>", false, 3},
		{"nested namespace", start + "<url><loc>" + item + `<x:loc xmlns:x="urn:test"/></loc></url></urlset>`, false, 3},
		{"index child", index + "<sitemap><loc>https://shop.example/child.xml<invalid/></loc></sitemap></sitemapindex>", false, 3},
		{"index text", index + "<sitemap><loc>https://shop.example/child.xml</loc></sitemap></sitemapindex>", true, 4},
		{"normalized child", index + "<sitemap><loc>https://SHOP.EXAMPLE:443/child.xml</loc></sitemap></sitemapindex>", true, 4},
		{"foreign child", index + "<sitemap><loc>https://other.example/child.xml</loc></sitemap></sitemapindex>", false, 3},
		{"duplicate child", index + "<sitemap><loc>https://shop.example/child.xml</loc><loc>https://shop.example/child.xml</loc></sitemap></sitemapindex>", false, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := singlePage(t, "/чай/", "")
			p.Policy.Sitemaps = []string{"/sitemap.xml"}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Release-ID", "live")
				switch r.URL.Path {
				case "/robots.txt":
					fmt.Fprintln(w, "User-agent: *\nAllow: /")
				case "/sitemap.xml":
					fmt.Fprint(w, tc.xml)
				case "/child.xml":
					fmt.Fprint(w, good)
				case "/чай/":
					fmt.Fprint(w, "<html></html>")
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			opts := Defaults()
			opts.Local, opts.RPS = true, 500
			s, err := p.Scan(t.Context(), srv.URL, "live", opts)
			if err != nil || s.Requests != tc.requests || s.Sitemap.Complete != tc.valid || s.Sitemap.Listed["p"] != tc.valid || (s.Sitemap.Issue == "") != tc.valid {
				t.Fatalf("%+v, %v", s, err)
			}
		})
	}
}
