package guard

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

func scanFixture(t *testing.T, p *Plan, serve http.HandlerFunc) Snapshot {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Release-ID", "build")
		if r.URL.Path == "/robots.txt" {
			fmt.Fprintln(w, "User-agent: *\nAllow: /")
			return
		}
		serve(w, r)
	}))
	defer srv.Close()
	opts := Defaults()
	opts.Local, opts.RPS, opts.Retries = true, 500, 0
	s, err := p.Scan(t.Context(), srv.URL, "build", opts)
	if err != nil || s.Fatal != "" || !s.Verified {
		t.Fatal(err, s.Fatal)
	}
	return s
}

// Compare a changed violation with an exception for the previous observation.
// Each caller also supplies a control that must still match the exception.
func checkException(t *testing.T, p *Plan, prev, same, changed Snapshot) {
	t.Helper()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	initial := p.Evaluate(prev, prev, now)
	row := initial.Rows[len(initial.Rows)-1]
	if initial.Code != 0 || row.Change != "existing" {
		t.Fatalf("expected existing issue: %+v", row)
	}
	p.Policy.Exceptions = []Exception{{Rule: row.Rule, Case: row.Case, Actual: row.Actual, Until: "2026-01-02"}}
	defer func() { p.Policy.Exceptions = nil }()
	if r := p.Evaluate(prev, same, now); r.Code != 0 || r.Rows[len(r.Rows)-1].Decision != "waived" {
		t.Fatalf("lost waiver: %+v", r.Rows)
	}
	r := p.Evaluate(prev, changed, now)
	if r.Code != 1 || r.Regressions != 1 || r.Rows[len(r.Rows)-1].Decision != "block" {
		t.Errorf("changed violation accepted: %+v", r.Rows[len(r.Rows)-1])
	}
	data, err := json.Marshal([]any{prev, same, changed, r})
	if err != nil || strings.Contains(string(data), "private-") {
		t.Fatal("private evidence persisted", err)
	}
}

func TestMultipleRedirectLocations(t *testing.T) {
	csv := CSVHeader + "\nold,old,/old,301,,p,,,,,,,\np,page,/item/,200,,,,,,,,,\n"
	p, err := Parse([]byte(strings.Replace(auditPolicy, "cases: 1", "cases: 2", 1)), []byte(csv))
	if err != nil {
		t.Fatal(err)
	}
	scan := func(locations ...string) Snapshot {
		return scanFixture(t, p, func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/old" {
				fmt.Fprint(w, "<html></html>")
				return
			}
			for _, loc := range locations {
				w.Header().Add("Location", loc)
			}
			w.WriteHeader(301)
		})
	}
	now := time.Now()
	ok := scan("/item/")
	if r := p.Evaluate(ok, ok, now); r.Code != 0 {
		t.Fatal(r.Summary())
	}
	first := scan("/item/", "/?token=private-A")
	r := p.Evaluate(ok, first, now)
	if r.Code != 1 || !strings.Contains(r.Rows[0].Actual, "multiple Location") {
		t.Fatal(r.Summary())
	}
	p.Policy.Exceptions = []Exception{{Rule: "HTTP", Case: "old", Actual: r.Rows[0].Actual, Until: "2099-12-31"}}
	if r := p.Evaluate(ok, first, now); r.Code != 0 {
		t.Fatal(r.Summary())
	}
	for _, other := range []Snapshot{scan("/item/", "/item/"), scan("/item/", "/?token=private-B"), scan("/?token=private-A", "/item/")} {
		result := p.Evaluate(first, other, now)
		if result.Code != 1 || result.Regressions != 1 {
			t.Error(result.Summary())
		}
		data, _ := json.Marshal([]any{first, other, result})
		if strings.Contains(string(data), "private-") {
			t.Fatal("redirect value leaked")
		}
	}
}

func TestHTTPWaiverDoesNotWaiveHTML(t *testing.T) {
	p := singlePage(t, "/", "  - {id: CAN, check: canonical, expect: self}\n")
	a := parsedSnapshot(t, p, map[string]string{"p": `<link rel="canonical" href="https://shop.example/">`})
	b := parsedSnapshot(t, p, nil)
	b.Pages["p"] = Facts{Status: 404}
	now := time.Now()
	if r := p.Evaluate(a, b, now); r.Code != 1 || r.Blockers != 1 || r.Unknown != 0 {
		t.Fatal(r.Summary())
	}
	p.Policy.Exceptions = []Exception{{Rule: "HTTP", Case: "p", Actual: "404", Until: "2099-12-31"}}
	for range 2 {
		if r := p.Evaluate(a, b, now); r.Code != 2 || r.Unknown != 1 || r.Warnings != 1 {
			t.Error(r.Summary())
		}
		p.Policy.Rules[0], p.Policy.Rules[1] = p.Policy.Rules[1], p.Policy.Rules[0]
	}
	p.Policy.Rules[1].Mode = "observe"
	if r := p.Evaluate(a, b, now); r.Code != 0 {
		t.Error(r.Summary())
	}
}

func TestInternalSKUResolution(t *testing.T) {
	p := singlePage(t, "/", "  - {id: LINKS, check: links, expect: no_sku}\n")
	const anchor = `<a href="/p?sku=private-A">Item</a>`
	const external = `<base href="https://outside.example/">`
	const local = `<base href="https://shop.example/">`
	const spaced = `<a href="/blue shoes?sku=private-A">Item</a>`
	baseline := parsedSnapshot(t, p, nil)
	for _, tc := range []struct {
		name, body string
		links      int
	}{
		{"empty base", `<base href="">` + external + anchor, 1},
		{"no href", `<base target="_blank">` + external + anchor, 0},
		{"first href", external + local + anchor, 0},
		{"late base", anchor + external, 0},
		{"invalid first base", `<base href="http://[">` + local + anchor, 0},
		{"absolute despite bad base", `<base href="http://["><a href="https://shop.example/p?sku=private-A">`, 1},
		{"data base", `<base href="data:text/plain,none">` + external + anchor, 1},
		{"script base", `<base href="javascript:void(0)">` + anchor, 1},
		{"base separator", `<base href="/path\test">` + anchor, 1},
		{"base userinfo", `<base href="https://private-name@shop.example/">` + anchor, 1},
		{"link userinfo", `<a href="https://private-name@shop.example/path?sku=private-A">`, 1},
		{"unescaped percent", `<a href="/p%2?sku=private-A">`, 1},
		{"path separator", `<a href="\path\xx?sku=private-A">`, 1},
		{"query separator", `<a href="/q?sku=a\b">`, 1},
		{"relative scheme", `<a href="https:/item?sku=private-A">`, 1},
		{"extra slashes local", `<a href="///shop.example/item?sku=private-A">`, 1},
		{"extra slashes external", `<a href="///outside.example/item?sku=private-A">`, 0},
		{"external backslashes", `<a href="\\outside.example\item?sku=private-A">`, 0},
		{"template", `<template>` + external + `</template>` + anchor, 1},
		{"space path", spaced, 1},
		{"space in parameter", `<area href="/p?sku=private-A B">`, 1},
		{"whitespace", "<a href=\"/p?s\tk\nu=private-A\">", 1},
		{"semicolon", `<a href="/p?sku=private-A;B">`, 1},
		{"escaped key", `<a href="/p?ref=1&amp;%73ku=private-A">`, 1},
		{"fragment", `<a href="/p#?sku=private-A">`, 0},
		{"encoded ampersand", `<a href="/p?note=a%26sku=private-A">`, 0},
		{"external", external + spaced, 0},
		{"preview", `<a href="https://preview.example/p?sku=private-A">`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := parsedSnapshot(t, p, map[string]string{"p": tc.body})
			r := p.Evaluate(baseline, s, time.Now())
			if s.Pages["p"].Links != tc.links || r.Code != tc.links {
				t.Fatalf("%+v", r.Rows[1])
			}
			data, _ := json.Marshal([]any{s, r})
			if strings.Contains(string(data), "private-") {
				t.Fatal("link leaked")
			}
		})
	}
	literal := parsedSnapshot(t, p, map[string]string{"p": spaced})
	encoded := parsedSnapshot(t, p, map[string]string{"p": strings.Replace(spaced, "blue shoes", "blue%20shoes", 1)})
	if encoded.Pages["p"].SKUHash != literal.Pages["p"].SKUHash {
		t.Error("browser-equivalent paths diverged")
	}
}

func TestLinkResolutionLimit(t *testing.T) {
	p := singlePage(t, "/", "  - {id: LINKS, check: links, expect: no_sku}\n")
	largeBase := `<base href="/` + strings.Repeat("x", 8192) + `/">`
	s := parsedSnapshot(t, p, map[string]string{"p": largeBase + strings.Repeat(`<a href="?q=1"></a>`, 8192)})
	if r := p.Evaluate(parsedSnapshot(t, p, nil), s, time.Now()); r.Code != 2 || r.Rows[1].Decision != "unknown" || r.Rows[0].Decision != "pass" {
		t.Fatal(r.Summary())
	}
}

func FuzzNavigationLinks(f *testing.F) {
	for _, s := range []string{"", "?", "#", "https://[", "///shop.example/", "/path?sku=A;B", `\p?q=1&sku=B`, "file:///C:/", "data:text/plain,abc"} {
		f.Add(s, "/item?sku=A")
		f.Add("/", s)
	}
	p := Plan{Policy: Policy{PublicOrigin: "https://shop.example"}}
	page, _ := url.Parse(p.Policy.PublicOrigin + "/")
	f.Fuzz(func(t *testing.T, baseHref, href string) {
		if len(baseHref)+len(href) > 8192 {
			return
		}
		base, err := documentBase(page, baseHref)
		if err != nil {
			t.Fatal(err)
		}
		var a, b Facts
		p.skuLinks(&a, base, "", []string{href, "/p?sku=A"})
		p.skuLinks(&b, base, "", []string{"/p?sku=A", href})
		if a.Links != b.Links || a.SKUHash != b.SKUHash || a.FirstSKU != b.FirstSKU ||
			(a.Links == 0) != (a.SKUHash == "") || (a.Links > 0 && a.FirstSKU != "[unlisted SKU]") {
			t.Fatalf("unstable or unredacted link evidence: %+v %+v", a, b)
		}
	})
}

func TestCombinedNoindex(t *testing.T) {
	p := singlePage(t, "/", "  - {id: IDX, check: indexing, expect: open, mode: no_regression}\n")
	page := func(header string, ambiguous bool, meta string) Snapshot {
		s := parsedSnapshot(t, p, nil)
		f := Facts{Status: 200}
		h := http.Header{"Content-Type": {"text/html"}, "X-Robots-Tag": {header}}
		p.extract(&f, p.ByID["p"], h, []byte("<head>"+meta+"</head>"), "", ambiguous)
		s.Pages["p"] = f
		return s
	}
	const meta = `<meta name=robots content=noindex>`
	a := page("", false, meta)
	b := page("googlebot: noindex", false, meta+meta)
	checkException(t, p, a, page("otherbot: none", false, meta), b)
	checkException(t, p, b, page("none", false, meta), a)
	if got := page("noindex", true, meta).Pages["p"].Index; got != "meta noindex" {
		t.Fatal(got)
	}
	if got := page("noindex", true, "").Pages["p"].Index; got != "" {
		t.Fatal(got)
	}
}

func TestInvalidHreflangIdentity(t *testing.T) {
	policy := strings.Replace(auditPolicy, "cases: 1", "cases: 2", 1) + "  - {id: LANG, check: hreflang, roles: [parent], expect: cluster, mode: no_regression}\n"
	catalog := CSVHeader + "\np,parent,/item/,200,,,en,group,p1,,,,\nu,alternate,/uk/,200,,,uk,group,p1,,,,\n"
	p, err := Parse([]byte(policy), []byte(catalog))
	if err != nil {
		t.Fatal(err)
	}
	const valid = `<link rel=alternate hreflang=en href="https://shop.example/item/"><link rel=alternate hreflang=uk href="https://shop.example/uk/">`
	page := func(tags string) Snapshot {
		return parsedSnapshot(t, p, map[string]string{"p": valid + tags, "u": valid})
	}
	const a = `<link rel=alternate hreflang="private-lang" href="https://shop.example/?token=private-A">`
	b := strings.Replace(a, "private-A", "private-B", 1)
	c := strings.Replace(a, "private-lang", "private-other", 1)
	for _, changed := range []string{b, c, a + b} {
		checkException(t, p, page(a), page(a+a), page(changed))
	}
	checkException(t, p, page(a+b), page(b+a), page(a+c))
	var tags strings.Builder
	for i := range 129 {
		fmt.Fprintf(&tags, `<link rel=alternate hreflang="bad!" href="https://shop.example/%d">`, i)
	}
	if r := p.Evaluate(page(""), page(tags.String()), time.Now()); r.Code != 2 {
		t.Fatal(r.Summary())
	}
}

func TestSitemapEmptyEvidence(t *testing.T) {
	const valid = `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url><loc>https://shop.example/other</loc></url></urlset>`
	const empty = `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"/>`
	p := singlePage(t, "/", "  - {id: MAP, check: sitemap, expect: absent}\nsitemaps: [/a.xml, /b.xml]\n")
	scan := func(a, b string) Snapshot {
		return scanFixture(t, p, func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/a.xml":
				fmt.Fprint(w, a)
			case "/b.xml":
				fmt.Fprint(w, b)
			default:
				fmt.Fprint(w, "<html></html>")
			}
		})
	}
	baseline := scan(valid, valid)
	for _, body := range []string{"", " \n", "<!-- comment -->", `<?xml version="1.0"?>`} {
		s := scan(body, valid)
		if r := p.Evaluate(baseline, s, time.Now()); s.Sitemap.Complete || r.Code != 2 {
			t.Errorf("%q: %s", body, r.Summary())
		}
		if r := p.Evaluate(s, baseline, time.Now()); r.Code != 2 {
			t.Errorf("baseline %q: %s", body, r.Summary())
		}
	}
	p.Policy.Rules[1].Expect = "clean"
	p.Policy.Rules[1].Mode = "no_regression"
	a := scan(empty, valid)
	checkException(t, p, a, a, scan(valid, empty))
	checkException(t, p, a, a, scan(empty, empty))
}
