package guard_test

import (
	"fmt"
	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func generated(t *testing.T, n int, sampling string) *guard.Plan {
	t.Helper()
	yaml := fmt.Sprintf(`version: 1
profile: load
inventory: cases.csv
public_origin: https://shop.example
build_header: X-Release-ID
required_cases: %d
rules:
  - {id: HTTP, check: http}
  - {id: CAN, check: canonical, expect: self}
  - {id: ROBOTS, check: robots, expect: allow}
  - {id: INDEX, check: indexing, expect: open}
%s`, n, sampling)
	var csv strings.Builder
	fmt.Fprintln(&csv, guard.CSVHeader)
	for i := 0; i < n; i++ {
		fmt.Fprintf(&csv, "p%d,product,/product/%d/,200,,,%s,,,,,,\n", i, i, iLocale(i))
	}
	p, e := guard.Parse([]byte(yaml), []byte(csv.String()))
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func iLocale(i int) string {
	if i%2 == 0 {
		return "en"
	}
	return "uk"
}
func TestStratifiedSampling(t *testing.T) {
	const sampling = "sampling: {seed: stable, per_locale: {product: 10}, pinned: [p99]}"
	a, b := generated(t, 1000, sampling), generated(t, 1000, sampling)
	if a.Hash != b.Hash || len(a.Cases) < 20 || len(a.Cases) > 21 || a.SelectedBy["p99"] != "pinned" {
		t.Fatal(a.Hash, b.Hash, len(a.Cases))
	}
}
func TestTenThousandURLs(t *testing.T) {
	if os.Getenv("GUARD_LOAD") != "1" {
		t.Skip("set GUARD_LOAD=1 for 20,002 HTTP requests")
	}
	const n = 10000
	p := generated(t, n, "")
	serve := func(id string, broken bool) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-Release-ID", id)
			if r.URL.Path == "/robots.txt" {
				fmt.Fprintln(w, "User-agent: *\nAllow: /")
				return
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			url := r.URL.Path
			if broken && url == "/product/9999/" {
				url = "/product/1/"
			}
			fmt.Fprintf(w, `<html><head><link rel="canonical" href="https://shop.example%s"></head><body>Tea</body></html>`, url)
		}))
	}
	a, b := serve("base", false), serve("next", true)
	defer a.Close()
	defer b.Close()
	started := time.Now()
	snapshots := make(chan guard.Snapshot, 2)
	for id, srv := range map[string]*httptest.Server{"base": a, "next": b} {
		go func() {
			o := options()
			o.Workers = 12
			s, e := p.Scan(t.Context(), srv.URL, id, o)
			if e != nil {
				t.Error(e)
			}
			snapshots <- s
		}()
	}
	left, right := <-snapshots, <-snapshots
	if left.Build != "base" {
		left, right = right, left
	}
	r := p.Evaluate(left, right, time.Now())
	if r.Code != 1 || r.Requests != 20002 || r.Received != n || len(r.Rows) != n*4 || r.Blockers != 1 || !strings.Contains(r.Summary(), "/product/9999/") {
		t.Fatal(r.Summary())
	}
	if err := r.Write(t.TempDir(), "en"); err != nil {
		t.Fatal(err)
	}
	t.Logf("elapsed incl. HTML and JSON %v, %d HTTP requests, %d checks, caught final URL", time.Since(started), r.Requests, len(r.Rows))
}
