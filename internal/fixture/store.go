// Package fixture provides a synthetic storefront. No customer data or network access required.
package fixture

import (
	"fmt"
	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
	"html"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
)

var Scenarios = []string{"unchanged", "partial", "fixed", "rollback", "double", "duplicate", "conflict", "wrong-product", "wrong-locale", "preview", "js-only", "blocked", "noindex", "heading", "otherbot", "lost-product", "invalid-product", "limited-product", "wrong-weight", "missing-parent", "link257", "listed", "incomplete", "listed-partial", "broken-lang", "no-return", "redirect", "login", "mixed", "rate-limit", "bad-map", "outage", "header", "fixed-other", "both", "missing-alternate"}

func Store(p *guard.Plan, scenario, id string) http.Handler {
	var hits atomic.Int64
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Release-ID", id)
		if scenario == "mixed" && hits.Add(1) > 5 {
			w.Header().Set("X-Release-ID", "another-release")
		}
		host := p.Policy.PublicOrigin
		switch r.URL.Path {
		case "/robots.txt":
			w.Header().Set("Content-Type", "text/plain")
			fmt.Fprint(w, "User-agent: *\nAllow: /\n")
			if scenario == "blocked" {
				fmt.Fprint(w, "User-agent: Googlebot\nDisallow: /*?sku=\n")
			}
			return
		case "/sitemap.xml":
			w.Header().Set("Content-Type", "application/xml")
			if scenario == "bad-map" {
				fmt.Fprint(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><url>`)
				return
			}
			fmt.Fprintf(w, `<sitemapindex xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"><sitemap><loc>%s/catalog.xml</loc></sitemap>`, host)
			if scenario == "incomplete" || scenario == "listed-partial" {
				fmt.Fprintf(w, "<sitemap><loc>%s/partial.xml</loc></sitemap>", host)
			}
			fmt.Fprint(w, "</sitemapindex>")
			return
		case "/partial.xml":
			w.WriteHeader(429)
			return
		case "/catalog.xml":
			w.Header().Set("Content-Type", "application/xml")
			fmt.Fprint(w, `<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">`)
			for _, c := range p.Cases {
				if c.Status == 200 && (c.Parent == "" || scenario == "listed" || scenario == "listed-partial") {
					fmt.Fprintf(w, "<url><loc>%s%s</loc></url>", host, html.EscapeString(c.Path))
				}
			}
			fmt.Fprint(w, "</urlset>")
			return
		}
		c, ok := p.ByPath[r.URL.RequestURI()]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if c.Redirect != "" {
			location := p.ByID[c.Redirect].Path
			if scenario == "redirect" {
				location = "/"
			}
			w.Header().Set("Location", location)
			w.WriteHeader(c.Status)
			return
		}
		if c.Status == 404 || scenario == "missing-parent" && c.ID == "sencha-uk" {
			http.NotFound(w, r)
			return
		}
		if scenario == "rate-limit" {
			w.WriteHeader(429)
			return
		}
		if scenario == "outage" {
			w.WriteHeader(503)
			return
		}
		if scenario == "login" {
			fmt.Fprint(w, "<html><title>Sign in</title><body><input type=password></body></html>")
			return
		}
		target := c.ID == "sencha-uk-S100"
		canonical := host + c.Path
		if c.Parent != "" {
			canonical = host + p.ByID[c.Parent].Path
		}
		if scenario == "unchanged" && c.Parent != "" || target && slices.Contains([]string{"partial", "rollback", "both"}, scenario) {
			canonical = host + c.Path
		}
		extra := ""
		if target {
			switch scenario {
			case "double":
				extra = `<link rel="canonical" href="https://shop.example/other/">`
			case "duplicate":
				extra = `<link rel="canonical" href="` + canonical + `">`
			case "preview":
				canonical = "https://preview.example/uk/tea/sencha/"
			case "wrong-product":
				canonical = host + "/uk/tea/matcha/"
			case "wrong-locale":
				canonical = host + "/en/tea/sencha/"
			case "conflict":
				w.Header().Set("Link", `<https://shop.example/other/>; rel="canonical"`)
			}
		}
		if c.ID == "category-uk" {
			switch scenario {
			case "noindex", "both":
				extra = `<meta name="robots" content="index"><meta name="googlebot" content="none">`
			case "header":
				w.Header().Add("X-Robots-Tag", "noindex")
			case "heading":
				w.Header().Add("X-Robots-Tag", "googlebot: noindex")
			case "otherbot":
				w.Header().Add("X-Robots-Tag", "bingbot: noindex")
			}
		}
		if scenario == "fixed-other" && c.ID == "category-en" {
			extra = `<meta name="robots" content="noindex">`
		}
		fmt.Fprintf(w, `<!doctype html><html lang="%s"><head><title>Tea · %s</title>%s`, c.Locale, c.ID, extra)
		if scenario == "js-only" && target {
			fmt.Fprintf(w, `<script>const l=document.createElement("link");l.rel="canonical";l.href=%q;document.head.append(l)</script>`, canonical)
		} else {
			fmt.Fprintf(w, `<link rel="canonical" href="%s">`, html.EscapeString(canonical))
		}
		if scenario == "missing-alternate" && c.ID == "sencha-en" {
			return
		}
		for _, lang := range []string{"uk", "en"} {
			path := p.Groups[c.Group][lang]
			if path == "" {
				continue
			}
			if scenario == "broken-lang" && c.Group == "sencha" && lang == "en" || scenario == "no-return" && c.ID == "sencha-en" && lang == "uk" {
				continue
			}
			fmt.Fprintf(w, `<link rel="alternate" hreflang="%s" href="%s%s">`, lang, host, path)
		}
		if c.Product != "" {
			data := fmt.Sprintf(`{"@context":"https://schema.org","@graph":[{"@type":"Product","productID":%q},{"@type":"BreadcrumbList"}]}`, c.Product)
			if c.ID == "sencha-uk" {
				switch scenario {
				case "lost-product":
					data = `[{"@type":"BreadcrumbList"},{"@type":"Product","productID":"matcha"}]`
				case "invalid-product":
					data = "{"
				case "limited-product":
					data = strings.Repeat(" ", 513<<10) + "{}"
				}
			}
			fmt.Fprintf(w, `<script type="application/ld+json">%s</script>`, data)
		}
		fmt.Fprintf(w, `</head><body data-seo-page="%s"><h1>%s</h1>`, c.Marker, c.ID)
		if c.SKU != "" {
			sku := c.SKU
			if scenario == "wrong-weight" && target {
				sku = "S50"
			}
			fmt.Fprintf(w, `<div data-selected-sku="%s" data-price="%s" data-currency="%s">%s · %s %s</div>`, sku, c.Price, c.Currency, sku, c.Price, c.Currency)
		}
		if scenario == "link257" && c.ID == "category-uk" {
			for i := range 256 {
				fmt.Fprintf(w, `<a href="/item/%d/">Tea</a>`, i)
			}
			fmt.Fprint(w, `<a href="/uk/tea/sencha/?sku=S100">Variation</a>`)
		}
		fmt.Fprint(w, `<a href="/uk/tea/sencha/">Sencha</a></body></html>`)
	})
}
