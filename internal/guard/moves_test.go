package guard_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
)

func table(t *testing.T, text string) guard.Moves {
	t.Helper()
	m, err := guard.ReadMoves([]byte(text), "https://shop.example", 301)
	if err != nil {
		t.Fatalf("%v in\n%s", err, text)
	}
	return m
}

func TestReadMovesAcceptsCommonTables(t *testing.T) {
	for name, text := range map[string]string{
		"paths":            "/a,/b\n/c,/d\n",
		"header":           "old,new\n/a,/b\n/c,/d\n",
		"Excel":            "\ufeffСтара адреса;Нова адреса\r\nhttps://shop.example/a;https://shop.example/b\r\nhttps://shop.example/c;https://shop.example/d\r\n",
		"numbered":         "№;Назва;Старий URL;Новий URL;Код\n301;Чай;/a;/b;301\n302;Кава;/c;/d;301\n",
		"tabs":             "From\tTo\tComment\n/a\t/b\tone, two\n/c\t/d\t\n",
		"reversed":         "New URL,Old URL\n/b,/a\n/d,/c\n",
		"www and http":     "http://www.shop.example/a,https://shop.example/b\nshop.example/c,www.shop.example/d\n",
		"title and blanks": "Redirects for launch\n\nold;new\n/a;/b\n;\n/c;/d\n",
		"repeated row":     "/a,/b\n/a,/b\n/c,/d\n",
		"Excel separator":  "sep=;\nold;new\n/a;/b\n/c;/d\n",
	} {
		m := table(t, text)
		if len(m.Rows) != 2 || m.Rows[0].Old != "/a" || m.Rows[0].New != "/b" || m.Rows[1].Old != "/c" || m.Rows[1].New != "/d" || m.Rows[0].Status != 301 || len(m.Issues) != 0 || m.NewSite != "" {
			t.Errorf("%s: %+v", name, m)
		}
	}
	m := table(t, "https://shop.example/a,https://new.example/a,308\nhttps://shop.example/чай?id=5,https://new.example/tea/,308\nhttps://shop.example/gone,,410\n")
	if m.NewSite != "https://new.example" || len(m.Rows) != 3 || m.Rows[0].New != "/a" || m.Rows[1].Old != "/%D1%87%D0%B0%D0%B9?id=5" || m.Rows[1].Status != 308 || m.Rows[2].New != "" || m.Rows[2].Status != 410 {
		t.Errorf("new domain: %+v", m)
	}
}

func TestReadMovesReportsBadRows(t *testing.T) {
	m := table(t, strings.Join([]string{
		"/ok,/fine",
		"/one,/two",
		"/two,/three",
		"/x,/y",
		"/y,/x",
		"/ok,/other",
		"/blog/*,/articles/*",
		"/empty,",
		"/away,https://partner.example/away",
		"https://other.example/a,/b",
		"/part,/page#prices",
		"word,/b",
		"/same,/same",
		"/h1,/",
		"/h2,/",
	}, "\n"))
	got := map[string]string{}
	for _, v := range m.Rows {
		got[v.Old] = v.New
	}
	if want := map[string]string{"/ok": "/fine", "/one": "/three", "/two": "/three", "/same": "/same", "/h1": "/", "/h2": "/"}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("rows: %v", got)
	}
	problems := map[int]string{}
	for _, v := range m.Issues {
		problems[v.Row] = v.Problem
	}
	for row, want := range map[int]string{
		0: "2 addresses lead to the home page", 2: "redirect chain, point this row at /three", 4: "redirect loop", 5: "redirect loop",
		6: "row 1 already sends this address to /fine", 7: "a pattern", 8: "no new address", 9: "another site", 10: "another site", 11: "after #", 12: "not an address",
	} {
		if !strings.Contains(problems[row], want) {
			t.Errorf("row %d: %q, want %q", row, problems[row], want)
		}
	}
	if len(problems) != 11 {
		t.Errorf("%d problems: %v", len(problems), problems)
	}
	for name, text := range map[string]string{"workbook": "PK\x03\x04rest", "UTF-16": "\xff\xfe/\x00a\x00", "one column": "/a\n/b\n", "empty": ""} {
		if _, err := guard.ReadMoves([]byte(text), "https://shop.example", 301); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	if _, err := guard.ReadMoves([]byte("/a,/b"), "https://shop.example", 200); err == nil {
		t.Error("200 accepted as a redirect status")
	}
}

// movedShop serves the live shop, or the new one with a section that moved
// from /blog/ to /guides/.
func movedShop(t *testing.T, pages []string, moved bool, broken map[string]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		self, path := "http://"+r.Host, r.URL.Path
		old := path
		if rest, ok := strings.CutPrefix(path, "/guides/"); ok && moved {
			old = "/blog/" + rest
		}
		switch {
		case path == "/robots.txt" && moved:
			fmt.Fprint(w, closedRobots)
			return
		case path == "/robots.txt":
			fmt.Fprint(w, "User-agent: *\nAllow: /\n")
			return
		case path == "/sitemap.xml":
			fmt.Fprint(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
			for _, p := range pages {
				fmt.Fprintf(w, "<url><loc>%s%s</loc></url>", self, p)
			}
			fmt.Fprint(w, "</urlset>")
			return
		case moved && broken[path] != "":
			if to := broken[path]; to != "404" && to != "noindex" {
				http.Redirect(w, r, self+to, http.StatusMovedPermanently)
				return
			} else if to == "404" {
				http.NotFound(w, r)
				return
			}
		case moved && old == path && strings.HasPrefix(path, "/blog/"):
			http.Redirect(w, r, self+"/guides/"+strings.TrimPrefix(path, "/blog/"), http.StatusMovedPermanently)
			return
		case !slices.Contains(pages, old) && path != "/":
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		robots := ""
		if moved && broken[path] == "noindex" || path == "/hidden/" {
			robots = `<meta name="robots" content="noindex">`
		}
		fmt.Fprintf(w, `<html><head>%s<link rel="canonical" href="%s%s"></head><body></body></html>`, robots, self, path)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMovedSection(t *testing.T) {
	pages := []string{"/", "/tea/", "/tea/green/", "/hidden/"}
	rows := []string{"Old URL;New URL"}
	for i := range 33 {
		pages = append(pages, fmt.Sprintf("/blog/post-%d/", i))
		rows = append(rows, fmt.Sprintf("/blog/post-%d/;/guides/post-%[1]d/", i))
	}
	live := movedShop(t, pages, false, nil)
	moves, err := guard.ReadMoves([]byte(strings.Join(rows, "\n")), live.URL, 301)
	if err != nil || len(moves.Rows) != 33 || len(moves.Issues) != 0 {
		t.Fatalf("%v %+v", err, moves)
	}
	// A low page limit must not drop a single row of the table.
	d, err := guard.NewDraft(t.Context(), live.URL, nil, 3, moves, options())
	if err != nil {
		t.Fatal(err)
	}
	count := map[string]int{}
	for _, c := range d.Plan.Cases {
		count[c.Role]++
	}
	if count["moved"] != 33 || count["new"] != 33 || len(d.Plan.Cases) != 69 {
		t.Fatalf("roles: %v\n%s", count, d.YAML)
	}
	r, _, _ := compare(t, d.Plan, live.URL, movedShop(t, pages, true, nil).URL, true)
	if r.Code != 0 || r.Blockers != 0 || r.Fixed != 0 || r.Received != 69 {
		t.Fatalf("a correct move must pass without repairs: %s", r.Summary())
	}
	broken := map[string]string{"/blog/post-1/": "/", "/blog/post-2/": "404", "/guides/post-3/": "404", "/guides/post-4/": "noindex"}
	r, _, _ = compare(t, d.Plan, live.URL, movedShop(t, pages, true, broken).URL, true)
	if r.Code != 1 || r.Blockers != 4 {
		t.Fatalf("want 4 blockers: %s", r.Summary())
	}
	for path, kind := range broken {
		rule := "HTTP"
		if kind == "noindex" {
			rule = "INDEX"
			if strings.Contains(string(d.YAML), "NEW-INDEX") {
				rule = "NEW-INDEX"
			}
		}
		if decision(r, rule, path) != "block" {
			t.Errorf("%s %s passed: %s", rule, path, r.Summary())
		}
	}
}

func TestMovesFindForgottenAndDeadPages(t *testing.T) {
	pages := []string{"/", "/tea/", "/hidden/", "/blog/", "/blog/post-1/", "/blog/post-2/", "/blog/post-3/", "/guides/post-1/"}
	live := movedShop(t, pages, false, nil)
	moves, err := guard.ReadMoves([]byte("/blog/post-1/,/guides/post-1/\n/blog/post-2/,/guides/post-2/\n/blog/typo/,/guides/typo/\n/tea/,/tea/\n/blog/post-9/,,410\n"), live.URL, 301)
	if err != nil {
		t.Fatal(err)
	}
	d, err := guard.NewDraft(t.Context(), live.URL, nil, 50, moves, options())
	if err != nil {
		t.Fatal(err)
	}
	roles := map[string]string{}
	for _, c := range d.Plan.Cases {
		roles[c.Path] = fmt.Sprint(c.Role, c.Status)
	}
	for path, want := range map[string]string{
		"/blog/": "blog200", "/blog/post-3/": "blog200", "/blog/post-1/": "moved301", "/guides/post-1/": "page200",
		"/guides/post-2/": "new200", "/blog/typo/": "moved301", "/tea/": "page200", "/blog/post-9/": "removed410",
	} {
		if roles[path] != want {
			t.Errorf("%s: %q, want %q", path, roles[path], want)
		}
	}
	if got := fmt.Sprint(d.Forgotten); len(d.Forgotten) != 2 || !strings.Contains(got, "/blog/ ") || !strings.Contains(got, "/blog/post-3/") {
		t.Errorf("forgotten: %s", got)
	}
	if got := fmt.Sprint(d.Table); len(d.Table) != 2 || !strings.Contains(got, "/blog/typo/") {
		t.Errorf("table: %s", got)
	}
	// The noindex that the live site already has stays a warning, while a new
	// page has to be indexable from the first day.
	for _, line := range []string{"id: INDEX, check: indexing, expect: open, mode: no_regression", "id: NEW-INDEX, check: indexing, expect: open, mode: require, roles: [new]", "id: ROBOTS, check: robots, expect: allow, mode: require, roles: [home, page, blog, moved, new]"} {
		if !strings.Contains(string(d.YAML), line) {
			t.Errorf("missing %q in\n%s", line, d.YAML)
		}
	}
	if csv := string(d.Review("en")); strings.Count(csv, "\r\n") != 5 || !strings.Contains(csv, "3,/blog/typo/,/guides/typo/,") {
		t.Errorf("review:\n%s", csv)
	}
}
