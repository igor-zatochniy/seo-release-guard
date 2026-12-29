package guard

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"github.com/igor-zatochniy/seo-release-guard/examples/storefront"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDirectives(t *testing.T) {
	for _, tc := range []struct {
		s    string
		want bool
	}{
		{"index,follow", false}, {"other: noindex", false}, {"bingbot: none, noindex", false}, {"GOOGLEBOT: noIndex, nofollow", true},
		{"bingbot: index, googlebot: none", true}, {"max-snippet: -1, noindex", true}, {"unknown-noindex", false},
	} {
		if directives(tc.s, true) != tc.want {
			t.Error(tc.s)
		}
	}
}
func TestServerMarkup(t *testing.T) {
	p, err := Parse(storefront.YAML, storefront.CSV)
	if err != nil {
		t.Fatal(err)
	}
	c := p.ByID["sencha-uk"]
	const link = `<link rel="CANONICAL" href="https://shop.example/uk/tea/sencha/">`
	for _, tc := range []struct{ html, count string }{
		{`<head><title>A</title>` + link + `</head>`, "pass"},
		{`<head><template>` + link + `</template></head>`, "fail"},
		{`<body>` + link, "fail"},
		{`<head>` + link + link + `</head>`, "fail"},
		{`<head><link rel="canonical" href="/uk/tea/sencha/"></head>`, "fail"},
		{`<head>` + link + `<script>foo()</script></head>`, "pass"},
		{`<head><link rel="canonical" href=""></head>`, "fail"},
		{`<head>` + link + `</head><body><template>` + link + `</template></body>`, "pass"},
	} {
		var f Facts
		p.extract(&f, c, http.Header{"Content-Type": {"text/html"}}, []byte(tc.html), "https://preview.example", false)
		if state, _ := p.canon(f, c); state != tc.count {
			t.Errorf("%s: %+v", tc.html, f)
		}
	}
}
func TestProductIdentity(t *testing.T) {
	for _, tc := range []struct{ json, want string }{
		{`{"@type":"Product","productID":"T"}`, "main"},
		{`[{"@type":["Thing","Product"],"sku":"T"}]`, "main"},
		{`{"@type":"ProductGroup","productGroupID":"T","hasVariant":[{"@id":"#V"}],"@graph":[{"@id":"#V","@type":"Product","sku":"S50"}]}`, "main"},
		{`{"@type":"ProductGroup","productGroupID":"T","hasVariant":{"@id":"#nope"}}`, "unknown"},
		{`{"@type":"Product","name":"No ID"}`, "unknown"},
		{`{"@type":"BreadcrumbList"}`, "missing Product"},
		{`{"@type":"Product","sku":"else"}`, "different product"},
		{`{`, "invalid JSON-LD"},
	} {
		s := productScan{}
		s.collect([]byte(tc.json))
		if got, _ := s.result(Case{Product: "T"}); got != tc.want {
			t.Error(tc.json, got)
		}
	}
}
func TestCompressedMap(t *testing.T) {
	p, err := Parse(storefront.YAML, storefront.CSV)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Release-ID", "one")
		if r.URL.Path == "/robots.txt" {
			fmt.Fprintln(w, "User-agent: *\nAllow: /")
			return
		}
		if r.URL.Path == "/sitemap.xml" {
			w.Header().Set("Content-Type", "application/gzip")
			gz := gzip.NewWriter(w)
			fmt.Fprint(gz, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9" xmlns:image="http://www.google.com/schemas/sitemap-image/1.1"><url><loc>https://shop.example/uk/tea/sencha/</loc><image:image><image:loc>https://example.org/photo.jpg</image:loc></image:image></url></urlset>`)
			gz.Close()
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	o := Defaults()
	o.Local = true
	o.RPS = 500
	s, e := p.Scan(context.Background(), srv.URL, "one", o)
	if e != nil || !s.Sitemap.Complete || !s.Sitemap.Listed["sencha-uk"] || s.Sitemap.Entries != 1 || s.Sitemap.Issue != "" {
		t.Fatal(s.Sitemap, e)
	}
}
func TestPrivacy(t *testing.T) {
	p, e := Parse(storefront.YAML, storefront.CSV)
	if e != nil {
		t.Fatal(e)
	}
	got := safePath("/a/?sku=S50&token=private")
	if strings.Contains(got, "private") || !strings.Contains(got, "S50") {
		t.Error(got)
	}
	var f Facts
	p.extract(&f, p.ByID["sencha-uk"], http.Header{"Content-Type": {"text/html"}}, []byte(`<head><link rel="canonical" href="https://shop.example/?token=private"></head>`), "", false)
	b, _ := json.Marshal(f)
	if bytes.Contains(b, []byte("private")) {
		t.Fatal(string(b))
	}
}
func TestSamplingClosesRelationships(t *testing.T) {
	raw := bytes.Replace(storefront.YAML, []byte("min_matches: 8"), []byte("min_matches: 2"), 1)
	raw = append(raw, []byte("\nsampling: {seed: sample, per_locale: {parent: 1, variant: 1}, pinned: [matcha-en-M50]}\n")...)
	p, e := Parse(raw, storefront.CSV)
	if e != nil {
		t.Fatal(e)
	}
	for _, id := range []string{"matcha-en-M50", "matcha-en", "matcha-uk", "sencha-uk", "sencha-en"} {
		if p.SelectedBy[id] == "" {
			t.Error("missing dependency", id)
		}
	}
	if len(p.Cases) >= p.Policy.RequiredCases {
		t.Fatal("expected a sample")
	}
}
func TestCancelledDuringScan(t *testing.T) {
	p, e := Parse(storefront.YAML, storefront.CSV)
	if e != nil {
		t.Fatal(e)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 80*time.Millisecond)
	defer cancel()
	o := Defaults()
	o.Local = true
	s, e := p.Scan(ctx, srv.URL, "one", o)
	if e != nil || s.Verified || p.Evaluate(s, s, time.Now()).Code == 0 || time.Since(start) > 3*time.Second {
		t.Fatal("deadline ignored", e)
	}
}
func FuzzPath(f *testing.F) {
	for _, s := range []string{"/", "/a/?sku=123", "/a/?sku=1&sku=2", "//wrong.host/path", "/tea/%2f/", "/a/../b", "/%00/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if validPath(s) {
			if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.Contains(s, "#") {
				t.Error(s)
			}
			_ = safePath(s)
		}
	})
}
