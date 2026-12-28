package guard

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/igor-zatochniy/seo-release-guard/internal/crawler"
	"github.com/igor-zatochniy/seo-release-guard/internal/international"
	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

// Facts contain no response bodies or arbitrary values taken from the website.
type Facts struct {
	Status                               int
	Problem, Location, Robots, Index, UI string
	HTML                                 bool
	Canonical, Header                    []string
	CanonUnknown                         bool
	Alternates                           map[string]string
	LangProblem                          string
	Links                                int
	FirstSKU                             string
	Marker                               bool
	Product                              string
}

func safePath(path string) string {
	u, e := url.Parse(path)
	if e != nil {
		return "[invalid]"
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			if k != "sku" || !ident.MatchString(q.Get(k)) {
				q.Set(k, "REDACTED")
			}
		}
		u.RawQuery = q.Encode()
	}
	return u.RequestURI()
}
func (p *Plan) Display(ref string) string {
	if c, ok := p.ByPath[ref]; ok {
		return safePath(c.Path)
	}
	if strings.HasPrefix(ref, "/") {
		return "[unlisted path]"
	}
	return ref
}
func resolved(base *url.URL, s string) (*url.URL, bool) {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, "\\\r\n\t ") {
		return nil, false
	}
	u, e := url.Parse(s)
	if e != nil || u.User != nil {
		return nil, false
	}
	u = base.ResolveReference(u)
	if u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" {
		return nil, false
	}
	u.Host, e = crawler.NormalizeAuthority(u)
	return u, e == nil
}

// ref never rewrites an absolute preview canonical into a production URL.
// Persist references by inventory ID so arbitrary query values cannot reach logs.
func (p *Plan) ref(base *url.URL, s string, absolute bool) string {
	u, ok := resolved(base, s)
	if !ok || strings.Contains(s, "#") {
		return "[invalid URL]"
	}
	if absolute {
		v, _ := url.Parse(strings.TrimSpace(s))
		if !v.IsAbs() {
			return "[relative URL]"
		}
	}
	if u.Scheme+"://"+u.Host != p.Policy.PublicOrigin {
		return "[wrong origin " + digest([]byte(u.Scheme + "://" + u.Host))[:10] + "]"
	}
	if c, yes := p.ByPath[u.RequestURI()]; yes {
		return c.ID
	}
	return "[unlisted " + digest([]byte(u.RequestURI()))[:12] + "]"
}
func (p *Plan) target(ref string) string {
	if c, ok := p.ByID[ref]; ok {
		return p.Display(c.Path)
	}
	return ref
}
func directives(v string, header bool) bool {
	applies := true
	for _, piece := range strings.Split(strings.ToLower(v), ",") {
		piece = strings.TrimSpace(piece)
		if k, rest, ok := strings.Cut(piece, ":"); header && ok && !strings.ContainsAny(strings.TrimSpace(k), " \t") && !slices.Contains([]string{"max-snippet", "max-video-preview", "max-image-preview", "unavailable_after"}, strings.TrimSpace(k)) {
			applies = strings.TrimSpace(k) == "googlebot" || strings.TrimSpace(k) == "*"
			piece = rest
		}
		if applies {
			for _, d := range strings.Fields(piece) {
				if d == "noindex" || d == "none" {
					return true
				}
			}
		}
	}
	return false
}
func hasToken(value, token string) bool {
	return slices.Contains(strings.Fields(strings.ToLower(value)), token)
}
func (p *Plan) extract(f *Facts, c Case, h http.Header, body []byte, origin string, ambiguous bool) {
	content, _, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if content != "text/html" && content != "application/xhtml+xml" {
		f.Problem = "expected HTML"
		return
	}
	reader, e := charset.NewReader(bytes.NewReader(body), h.Get("Content-Type"))
	if e != nil {
		f.Problem = "unreadable HTML"
		return
	}
	z := html.NewTokenizer(reader)
	z.SetMaxBuf(1 << 20)
	base, _ := url.Parse(p.Policy.PublicOrigin + c.Path)
	hasBase, head, inert, script := false, true, 0, false
	rawText := ""
	hc := crawler.CanonicalHeaders(h.Values("Link"))
	f.CanonUnknown = !hc.Complete
	for _, v := range hc.HTTP {
		f.Header = append(f.Header, p.ref(base, v.URL, true))
	}
	f.Index = "open"
	for _, v := range h.Values("X-Robots-Tag") {
		if directives(v, true) {
			f.Index = "header noindex"
		}
	}
	if ambiguous && f.Index != "open" {
		f.Index = ""
	}
	f.Alternates = map[string]string{}
	var products productScan
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			if z.Err() != io.EOF {
				f.Problem = "HTML read limit"
				return
			}
			break
		}
		if tt == html.TextToken && inert == 0 {
			b := z.Text()
			if script {
				products.collect(b)
				script = false
			} else if rawText == "" && len(bytes.TrimSpace(b)) != 0 {
				head = false
			}
			continue
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken && tt != html.EndTagToken {
			continue
		}
		t := z.Token()
		name := t.Data
		if name == "template" || name == "svg" || name == "math" {
			if tt == html.EndTagToken {
				inert = max(0, inert-1)
			} else if tt == html.StartTagToken {
				inert++
			}
			continue
		}
		if inert > 0 {
			continue
		}
		if tt == html.EndTagToken {
			if name == rawText {
				rawText = ""
			}
			if name == "head" {
				head = false
			}
			if name == "script" {
				script = false
			}
			continue
		}
		if name == "script" || name == "style" || name == "title" || name == "noscript" {
			rawText = name
		}
		if head && !slices.Contains([]string{"html", "head", "link", "script", "style", "meta", "base", "noscript", "title", "noframes", "basefont", "bgsound"}, name) {
			head = false
		}
		a := map[string]string{}
		for _, v := range t.Attr {
			if _, ok := a[v.Key]; !ok {
				a[v.Key] = strings.TrimSpace(v.Val)
			}
		}
		if c.Marker != "" && a["data-seo-page"] == c.Marker {
			f.Marker = true
		}
		switch name {
		case "base":
			if !hasBase && head {
				if u, ok := resolved(base, a["href"]); ok {
					base = u
					hasBase = true
				}
			}
		case "link":
			if !head {
				continue
			}
			if hasToken(a["rel"], "canonical") {
				if len(f.Canonical) < 16 {
					f.Canonical = append(f.Canonical, p.ref(base, a["href"], true))
				} else {
					f.CanonUnknown = true
				}
			}
			if hasToken(a["rel"], "alternate") && a["hreflang"] != "" {
				lang := strings.ToLower(a["hreflang"])
				if !international.ValidLanguage(lang) {
					f.LangProblem = "invalid language"
					continue
				}
				ref := p.ref(base, a["href"], true)
				if prev, ok := f.Alternates[lang]; ok && prev != ref {
					f.LangProblem = "conflicting targets"
				}
				if len(f.Alternates) < 128 {
					f.Alternates[lang] = ref
				} else {
					f.LangProblem = "limit"
				}
			}
		case "meta":
			if (strings.EqualFold(a["name"], "robots") || strings.EqualFold(a["name"], "googlebot")) && directives(a["content"], false) {
				f.Index = "meta noindex"
			}
		case "script":
			typ, _, _ := mime.ParseMediaType(a["type"])
			script = typ == "application/ld+json"
		case "a", "area":
			if u, ok := resolved(base, a["href"]); ok && (u.Scheme+"://"+u.Host == p.Policy.PublicOrigin || u.Scheme+"://"+u.Host == origin) && u.Query().Has("sku") {
				f.Links++
				if f.Links == 1 {
					if _, yes := p.ByPath[u.RequestURI()]; yes {
						f.FirstSKU = safePath(u.RequestURI())
					} else {
						f.FirstSKU = "[unlisted SKU]"
					}
				}
			}
		}
	}
	f.HTML = true
	f.Product = products.result(c)
}

type productScan struct {
	nodes            []map[string]any
	size, visits     int
	limited, invalid bool
}

func (s *productScan) collect(raw []byte) {
	s.size += len(raw)
	if s.size > 1<<20 || len(raw) > 512<<10 {
		s.limited = true
		return
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		s.invalid = true
		return
	}
	s.visit(v, 0)
}
func (s *productScan) visit(v any, depth int) {
	s.visits++
	if s.limited || depth > 32 || s.visits > 12000 {
		s.limited = true
		return
	}
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			s.visit(item, depth+1)
		}
	case map[string]any:
		if len(s.nodes) >= 2048 {
			s.limited = true
			return
		}
		s.nodes = append(s.nodes, x)
		for _, item := range x {
			s.visit(item, depth+1)
		}
	}
}
func typed(n map[string]any, t string) bool {
	list, ok := n["@type"].([]any)
	if !ok {
		list = []any{n["@type"]}
	}
	for _, v := range list {
		if v == t || v == "https://schema.org/"+t || v == "http://schema.org/"+t {
			return true
		}
	}
	return false
}
func (s productScan) result(c Case) string {
	if s.limited {
		return "unknown"
	}
	if s.invalid {
		return "invalid JSON-LD"
	}
	unknown, other := false, false
	byID := map[string]map[string]any{}
	for _, n := range s.nodes {
		if id, ok := n["@id"].(string); ok && len(n) > 1 {
			if _, exists := byID[id]; exists {
				return "unknown"
			}
			byID[id] = n
		}
	}
	for _, n := range s.nodes {
		if typed(n, "ProductGroup") && n["productGroupID"] == c.Product {
			list, ok := n["hasVariant"].([]any)
			if !ok {
				list = []any{n["hasVariant"]}
			}
			for _, v := range list {
				child, _ := v.(map[string]any)
				if id, ok := child["@id"].(string); ok && len(child) == 1 {
					child = byID[id]
				}
				if child == nil {
					unknown = true
					continue
				}
				if typed(child, "Product") && c.SKU == "" {
					return "main"
				}
			}
		}
		if !typed(n, "Product") {
			continue
		}
		if c.SKU != "" && n["sku"] == c.SKU || c.SKU == "" && (n["productID"] == c.Product || n["sku"] == c.Product) {
			return "main"
		}
		if n["sku"] == nil && n["productID"] == nil {
			unknown = true
		} else {
			other = true
		}
	}
	if unknown {
		return "unknown"
	}
	if other {
		return "different product"
	}
	return "missing Product"
}

func (p *Plan) canon(f Facts, c Case) (state, actual string) {
	if len(f.Canonical) > 1 {
		return "fail", fmt.Sprintf("%d HTML tags (first %s)", len(f.Canonical), p.target(f.Canonical[0]))
	}
	if len(f.Canonical) == 0 {
		return "fail", "missing HTML canonical"
	}
	want := c.ID
	if c.Parent != "" {
		want = c.Parent
	}
	got := f.Canonical[0]
	if got != want {
		return "fail", p.target(got)
	}
	for _, v := range f.Header {
		if v != got {
			return "fail", "HTTP Link conflicts: " + p.target(v)
		}
	}
	if f.CanonUnknown {
		return "unknown", "incomplete Link headers"
	}
	return "pass", p.target(got)
}

// Explain observed edges without following arbitrary targets from the page.
// An unresolved edge stays unresolved even if the other environment has it.
func (p *Plan) canonicalEvidence(s Snapshot, c Case) string {
	f := s.Pages[c.ID]
	parts := []string{fmt.Sprintf("HTML head ×%d · HTTP Link ×%d", len(f.Canonical), len(f.Header))}
	for _, ref := range f.Canonical {
		parts = append(parts, p.target(ref))
	}
	for _, ref := range f.Header {
		parts = append(parts, "HTTP: "+p.target(ref))
	}
	if len(f.Canonical) == 1 && f.Canonical[0] != c.ID {
		seen := map[string]bool{c.ID: true}
		ref := f.Canonical[0]
		for i := 0; i < 10; i++ {
			if seen[ref] {
				parts = append(parts, "cycle")
				break
			}
			seen[ref] = true
			next, exists := s.Pages[ref]
			if !exists || next.Problem != "" {
				parts = append(parts, "target unverified")
				break
			}
			parts = append(parts, fmt.Sprintf("target HTTP %d", next.Status))
			if len(next.Canonical) != 1 {
				break
			}
			if next.Canonical[0] == ref {
				parts = append(parts, "self-canonical")
				break
			}
			ref = next.Canonical[0]
			parts = append(parts, "chain → "+p.target(ref))
		}
	}
	return strings.Join(parts, " · ")
}
