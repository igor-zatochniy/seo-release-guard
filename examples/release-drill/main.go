// Command release-drill serves an isolated pair of stores for the PR experiment.
package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"

	"github.com/igor-zatochniy/seo-release-guard/examples/storefront"
	"github.com/igor-zatochniy/seo-release-guard/internal/fixture"
	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
)

func main() {
	base := flag.String("base", "", "baseline build ID")
	head := flag.String("head", "", "candidate build ID")
	page := flag.String("page", "examples/release-drill/sencha-100.html", "candidate product HTML")
	flag.Parse()
	if *base == "" || *head == "" || *head == *base {
		log.Fatal("two distinct build IDs required")
	}
	p, err := guard.Parse(storefront.YAML, storefront.CSV)
	if err != nil {
		log.Fatal(err)
	}
	product, err := os.ReadFile(*page)
	if err != nil {
		log.Fatal(err)
	}

	// Both stores start healthy. Only the exact S100 request uses the PR file.
	production := httptest.NewServer(fixture.Store(p, "fixed", *base))
	defer production.Close()
	rest := fixture.Store(p, "fixed", *head)
	candidate := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != p.ByID["sencha-uk-S100"].Path {
			rest.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("X-Release-ID", *head)
		_, _ = w.Write(product)
	}))
	defer candidate.Close()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	fmt.Printf("production=%s\ncandidate=%s\n", production.URL, candidate.URL)
	<-stop
}
