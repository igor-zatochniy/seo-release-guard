package guard_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
)

// shop is a small store without any Guard-specific markup or headers.
type shop struct {
	public       string // Origin used in canonical links and the sitemap, own address by default.
	robots       string
	header, meta bool                // noindex on every page
	status       map[string]int      // overrides 200
	canonical    map[string]string   // path → target path or absolute URL
	noindex      map[string]bool     // extra meta noindex
	maps         map[string][]string // file → paths
}

func (s shop) start(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		public := s.public
		if public == "" {
			public = "http://" + r.Host
		}
		path := r.URL.RequestURI()
		if path == "/robots.txt" {
			fmt.Fprint(w, strings.ReplaceAll(s.robots, "ORIGIN", public))
			return
		}
		if list, ok := s.maps[path]; ok {
			fmt.Fprint(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
			for _, p := range list {
				fmt.Fprintf(w, "<url><loc>%s%s</loc></url>", public, p)
			}
			fmt.Fprint(w, "</urlset>")
			return
		}
		known := path == "/"
		for _, list := range s.maps {
			known = known || slices.Contains(list, path)
		}
		if !known {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if s.header {
			w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		}
		if code := s.status[path]; code != 0 {
			if code >= 300 && code < 400 {
				w.Header().Set("Location", public+"/")
			}
			w.WriteHeader(code)
			return
		}
		target := path
		if v, ok := s.canonical[path]; ok {
			target = v
		}
		if strings.HasPrefix(target, "/") {
			target = public + target
		}
		fmt.Fprintf(w, `<!doctype html><html lang="uk"><head><title>%s</title><link rel="canonical" href="%s">`, path, target)
		if s.meta || s.noindex[path] {
			fmt.Fprint(w, `<meta name="robots" content="noindex">`)
		}
		if strings.HasPrefix(path, "/sencha") {
			fmt.Fprint(w, `<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","sku":"S1","name":"Sencha"}</script>`)
		}
		fmt.Fprint(w, `</head><body><a href="/">Home</a></body></html>`)
	}))
	t.Cleanup(srv.Close)
	return srv
}

var teaMaps = map[string][]string{
	"/category-sitemap.xml": {"/green/", "/black/"},
	"/product-sitemap.xml":  {"/green/sencha/", "/green/matcha/", "/black/assam/"},
}

const openRobots = "User-agent: *\nAllow: /\nSitemap: ORIGIN/category-sitemap.xml\nSitemap: ORIGIN/product-sitemap.xml\n"
const closedRobots = "User-agent: *\nDisallow: /\n"

func draft(t *testing.T, live shop) (*guard.Draft, *httptest.Server) {
	t.Helper()
	srv := live.start(t)
	d, err := guard.NewDraft(t.Context(), srv.URL, nil, 50, guard.Moves{}, options())
	if err != nil {
		t.Fatal(err)
	}
	return d, srv
}

func compare(t *testing.T, p *guard.Plan, live, preview string, closed bool) (guard.Result, guard.Snapshot, guard.Snapshot) {
	t.Helper()
	a, err := p.Scan(t.Context(), live, "", options())
	if err != nil {
		t.Fatal(err)
	}
	o := options()
	o.Closed = closed
	b, err := p.Scan(t.Context(), preview, "", o)
	if err != nil {
		t.Fatal(err)
	}
	return p.Evaluate(a, b, time.Now()), a, b
}

func decision(r guard.Result, rule, path string) string {
	for _, row := range r.Rows {
		if row.Rule == rule && row.URL == path {
			return row.Decision
		}
	}
	return ""
}

func TestClosedStagingFindsRealDefects(t *testing.T) {
	d, live := draft(t, shop{robots: openRobots, maps: teaMaps})
	p := d.Plan
	broken := shop{
		public: live.URL, robots: closedRobots, maps: teaMaps,
		status:    map[string]int{"/green/matcha/": 500},
		canonical: map[string]string{"/black/assam/": "/"},
		noindex:   map[string]bool{"/green/": true},
	}
	srv := broken.start(t)

	r, a, b := compare(t, p, live.URL, srv.URL, false)
	if r.Received != 0 || r.Code == 0 || !b.Unread() || a.Unread() {
		t.Fatalf("an undeclared closed preview must stay unread: %s", r.Summary())
	}
	// The same three defects must surface whether the preview uses the public
	// address in its links or its own one.
	for _, public := range []string{live.URL, ""} {
		broken.public = public
		srv := broken.start(t)
		r, _, _ := compare(t, p, live.URL, srv.URL, true)
		if r.Received != 6 || r.Code != 1 || r.Blockers != 3 || r.Deferred != 6 || r.Verified {
			t.Fatalf("public %q: %s", public, r.Summary())
		}
		for rule, path := range map[string]string{"HTTP": "/green/matcha/", "CANONICAL": "/black/assam/", "INDEX": "/green/"} {
			if decision(r, rule, path) != "block" {
				t.Errorf("public %q: %s %s is not blocked: %s", public, rule, path, r.Summary())
			}
		}
		if mentions := strings.Contains(r.Summary(), "staging address"); mentions != (public == "") {
			t.Errorf("public %q: wrong address note: %s", public, r.Summary())
		}
	}
}

func TestClosedStagingNeverApprovesItsOwnClosure(t *testing.T) {
	d, live := draft(t, shop{robots: openRobots, maps: teaMaps})
	for name, tc := range map[string]struct {
		preview  shop
		code     int
		deferred int
	}{
		"robots":           {shop{robots: closedRobots}, 0, 6},
		"meta":             {shop{robots: openRobots, meta: true}, 0, 6},
		"header":           {shop{robots: openRobots, header: true}, 0, 6},
		"all":              {shop{robots: closedRobots, header: true, meta: true}, 0, 12},
		"open":             {shop{robots: openRobots}, 0, 0},
		"header and page":  {shop{robots: openRobots, header: true, noindex: map[string]bool{"/black/": true}}, 1, 5},
		"one folder":       {shop{robots: "User-agent: *\nDisallow: /green/\n"}, 1, 0},
		"everything fails": {shop{robots: closedRobots, status: map[string]int{"/": 503, "/green/": 503, "/black/": 503, "/green/sencha/": 503, "/green/matcha/": 503, "/black/assam/": 503}}, 1, 6},
	} {
		t.Run(name, func(t *testing.T) {
			tc.preview.maps, tc.preview.public = teaMaps, live.URL
			r, a, b := compare(t, d.Plan, live.URL, tc.preview.start(t).URL, true)
			if r.Code != tc.code || r.Deferred != tc.deferred {
				t.Fatalf("want code %d and %d deferred: %s", tc.code, tc.deferred, r.Summary())
			}
			closed := tc.deferred > 0
			if closed != (b.Closed != nil) || closed != (len(r.Notes) > 0) || closed && r.Verified {
				t.Fatalf("closure is not reported: %+v %s", b.Closed, r.Summary())
			}
			// Replay needs no flag because the snapshot carries the closure.
			raw, err := json.Marshal(b)
			if err != nil {
				t.Fatal(err)
			}
			var saved guard.Snapshot
			if err = json.Unmarshal(raw, &saved); err != nil {
				t.Fatal(err)
			}
			if again := d.Plan.Evaluate(a, saved, time.Now()); again.Code != r.Code || again.Deferred != r.Deferred {
				t.Fatalf("replay differs: %s", again.Summary())
			}
			// A closed preview cannot later serve as production evidence.
			if closed {
				if r := d.Plan.Evaluate(b, a, time.Now()); r.Code != 2 {
					t.Fatalf("closed preview accepted as a baseline: %s", r.Summary())
				}
			}
		})
	}
}

func TestMixedAddressesStayStrict(t *testing.T) {
	d, live := draft(t, shop{robots: openRobots, maps: teaMaps})
	preview := shop{robots: closedRobots, maps: teaMaps, public: live.URL}
	srv := preview.start(t)
	// One template hardcodes the preview address while the rest is correct.
	preview.canonical = map[string]string{"/green/": srv.URL + "/green/"}
	r, _, b := compare(t, d.Plan, live.URL, preview.start(t).URL, true)
	if b.Closed.Host || r.Code != 1 || decision(r, "CANONICAL", "/green/") != "block" {
		t.Fatal(r.Summary())
	}
}

func TestClosedOptionRejectsPublicSite(t *testing.T) {
	d, live := draft(t, shop{robots: openRobots, maps: teaMaps})
	o := options()
	o.Closed = true
	if _, err := d.Plan.Scan(t.Context(), live.URL, "", o); err == nil {
		t.Fatal("the public site must never be scanned as closed staging")
	}
	o.AmbiguousHeaders = true
	if _, err := d.Plan.Scan(t.Context(), "http://127.0.0.1:1", "", o); err == nil {
		t.Fatal("conflicting noindex options accepted")
	}
}

func TestDraftDescribesLiveSite(t *testing.T) {
	maps := map[string][]string{"/sitemap.xml": {
		"/", "/category/green/", "/category/black/", "/product/a/", "/product/b/", "/blog/how-to-brew/",
		"/sencha.html", "/about/", "/%D1%87%D0%B0%D0%B9/", "/gone/", "/moved/", "/search/?q=tea",
	}}
	d, live := draft(t, shop{
		robots: "User-agent: *\nDisallow: /search/\n", maps: maps,
		status:    map[string]int{"/gone/": 404, "/moved/": 301},
		noindex:   map[string]bool{"/about/": true},
		canonical: map[string]string{"/product/b/": "/product/a/"},
	})
	roles := map[string]string{}
	for _, c := range d.Plan.Cases {
		roles[c.Path] = c.Role
	}
	want := map[string]string{
		"/": "home", "/category/green/": "category", "/category/black/": "category", "/product/a/": "product",
		"/product/b/": "product", "/blog/how-to-brew/": "blog", "/sencha.html": "product", "/about/": "page",
		"/%D1%87%D0%B0%D0%B9/": "page",
	}
	if fmt.Sprint(roles) != fmt.Sprint(want) {
		t.Errorf("roles: %v", roles)
	}
	if got := fmt.Sprint(d.Skipped); !strings.Contains(got, "/gone/ HTTP 404") || !strings.Contains(got, "/moved/ HTTP 301 → /") || !strings.Contains(got, "/search/") || len(d.Skipped) != 3 {
		t.Errorf("skipped: %s", got)
	}
	if got := fmt.Sprint(d.Existing); !strings.Contains(got, "/about/ indexing: meta noindex") || !strings.Contains(got, "/product/b/ canonical: /product/a/") || len(d.Existing) != 2 {
		t.Errorf("existing: %s", got)
	}
	for _, line := range []string{"id: CANONICAL, check: canonical, expect: self, mode: no_regression", "id: ROBOTS, check: robots, expect: allow, mode: require", "id: INDEX, check: indexing, expect: open, mode: no_regression"} {
		if !strings.Contains(string(d.YAML), line) {
			t.Errorf("missing %q in\n%s", line, d.YAML)
		}
	}
	// The saved files must load again and describe the live site without blockers.
	p, err := guard.Parse(d.YAML, d.CSV)
	if err != nil || p.Hash != d.Plan.Hash {
		t.Fatal(err)
	}
	same := shop{public: live.URL, robots: closedRobots, maps: maps, noindex: map[string]bool{"/about/": true},
		canonical: map[string]string{"/product/b/": "/product/a/"}}
	if r, _, _ := compare(t, p, live.URL, same.start(t).URL, true); r.Code != 0 || r.Blockers != 0 || r.Warnings != 2 {
		t.Fatal(r.Summary())
	}
}

func TestDraftAcceptsMovedPages(t *testing.T) {
	d, live := draft(t, shop{robots: openRobots, maps: teaMaps})
	// /green/matcha/ moves to /matcha/, as the comment in guard.yaml describes.
	table := strings.Replace(string(d.CSV), "green-matcha,product,/green/matcha/,200,,,", "green-matcha,moved,/green/matcha/,301,,matcha,", 1) +
		"matcha,product,/matcha/,200,,,,,,,,,\n"
	policy := strings.Replace(string(d.YAML), "required_cases: 6", "required_cases: 7", 1)
	p, err := guard.Parse([]byte(policy), []byte(table))
	if err != nil {
		t.Fatal(err)
	}
	preview := func(target string) string {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			self := "http://" + r.Host
			switch r.URL.Path {
			case "/robots.txt":
				fmt.Fprint(w, closedRobots)
			case "/green/matcha/":
				http.Redirect(w, r, self+target, http.StatusMovedPermanently)
			default:
				w.Header().Set("Content-Type", "text/html")
				fmt.Fprintf(w, `<html><head><link rel="canonical" href="%s%s"></head><body></body></html>`, self, r.URL.Path)
			}
		})).URL
	}
	if r, _, _ := compare(t, p, live.URL, preview("/matcha/"), true); r.Code != 0 || r.Received != 7 {
		t.Fatal(r.Summary())
	}
	if r, _, _ := compare(t, p, live.URL, preview("/"), true); r.Code != 1 || decision(r, "HTTP", "/green/matcha/") != "block" {
		t.Fatal(r.Summary())
	}
}

func TestDraftSelection(t *testing.T) {
	var products []string
	for i := range 400 {
		products = append(products, fmt.Sprintf("/item-%03d/", i))
	}
	live := shop{robots: openRobots, maps: map[string][]string{"/category-sitemap.xml": {"/green/", "/black/", "/white/"}, "/product-sitemap.xml": products}}
	srv := live.start(t)
	d, err := guard.NewDraft(t.Context(), srv.URL, nil, 20, guard.Moves{}, options())
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	last := ""
	for _, c := range d.Plan.Cases {
		count[c.Role]++
		last = c.Path
	}
	if d.Found != 404 || count["home"] != 1 || count["category"] != 3 || count["product"] != 16 || last != "/item-375/" {
		t.Fatalf("found %d, %v, last %s", d.Found, count, last)
	}
}

// One flat list for every page type and two languages, with far more filter
// pages than sections, as large shop platforms publish it.
func TestDraftPrefersSectionsToFilters(t *testing.T) {
	var paths []string
	for _, lang := range []string{"/ru", ""} {
		for i := range 60 {
			paths = append(paths, fmt.Sprintf("%s/product/tea-%d", lang, i), fmt.Sprintf("%s/tea/f/country=%d", lang, i), fmt.Sprintf("%s/tea/green/f/kind=%d", lang, i))
		}
		paths = append(paths, lang+"/blog", lang+"/blog/how-to-brew", lang+"/contacts", lang+"/delivery", lang+"/tea/green", lang+"/tea", lang+"/gifts")
	}
	paths = append(paths, "/ru")
	srv := shop{robots: "User-agent: *\n", maps: map[string][]string{"/sitemap.xml": paths}}.start(t)
	d, err := guard.NewDraft(t.Context(), srv.URL, nil, 40, guard.Moves{}, options())
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	count := map[string]int{}
	for _, c := range d.Plan.Cases {
		roles[c.Path] = c.Role
		count[c.Role]++
	}
	for path, role := range map[string]string{
		"/": "home", "/ru": "home", "/tea": "category", "/ru/tea": "category", "/tea/green": "category", "/ru/tea/green": "category",
		"/gifts": "page", "/contacts": "page", "/ru/delivery": "page", "/blog": "blog", "/ru/blog/how-to-brew": "blog",
	} {
		if roles[path] != role {
			t.Errorf("%s: %q, want %q", path, roles[path], role)
		}
	}
	if len(d.Plan.Cases) != 40 || count["product"] == 0 {
		t.Errorf("%d pages: %v", len(d.Plan.Cases), count)
	}
}

func TestDraftExplainsUnusableSites(t *testing.T) {
	other := shop{robots: openRobots, maps: teaMaps}.start(t)
	redirect := httptest.NewServer(http.RedirectHandler(other.URL+"/robots.txt", http.StatusMovedPermanently))
	t.Cleanup(redirect.Close)
	for name, tc := range map[string]struct{ origin, want string }{
		"no sitemap":      {shop{robots: "User-agent: *\n"}.start(t).URL, "--sitemap"},
		"other address":   {redirect.URL, "use that address"},
		"foreign sitemap": {shop{public: other.URL, robots: openRobots}.start(t).URL, "use that address"},
		"closed site":     {shop{robots: closedRobots, maps: teaMaps}.start(t).URL, "closes the live site"},
	} {
		if _, err := guard.NewDraft(t.Context(), tc.origin, nil, 10, guard.Moves{}, options()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if d, err := guard.NewDraft(t.Context(), other.URL, []string{"/product-sitemap.xml"}, 10, guard.Moves{}, options()); err != nil || len(d.Plan.Cases) != 4 {
		t.Errorf("explicit sitemap: %v", err)
	}
	if _, err := guard.NewDraft(t.Context(), other.URL, []string{"https://shop.example/map.xml"}, 10, guard.Moves{}, options()); err == nil {
		t.Error("sitemap outside the site accepted")
	}
}
