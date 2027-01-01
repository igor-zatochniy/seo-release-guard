package guard

import (
	"bytes"
	"encoding/json"
	"net/url"
	"strings"

	"github.com/igor-zatochniy/seo-release-guard/internal/crawler"
)

type productScan struct {
	nodes, roots []map[string]any
	page, base   *url.URL
	size, visits int
	incomplete   bool
	invalid      []string
}

func (s *productScan) collect(raw []byte) {
	s.size += len(raw)
	if s.incomplete || s.size > 1<<20 || len(raw) > 512<<10 {
		s.incomplete = true
		return
	}
	// Validate before adding any nodes. A partial object from a broken
	// script must never enter the graph built from the other scripts.
	if !json.Valid(raw) {
		if len(s.invalid) >= 2048 {
			s.incomplete = true
			return
		}
		s.invalid = append(s.invalid, digest(bytes.TrimSpace(raw)))
		return
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if _, ok := s.readValue(d, 0, true); !ok {
		s.incomplete = true
	}
}

// Read each object member before inserting it. Unmarshalling directly into
// a map loses duplicate names, including names spelled with JSON escapes.
func (s *productScan) readValue(d *json.Decoder, depth int, root bool) (any, bool) {
	s.visits++
	if depth > 32 || s.visits > 12000 {
		return nil, false
	}
	token, err := d.Token()
	if err != nil {
		return nil, false
	}
	switch token {
	case json.Delim('['):
		var items []any
		for d.More() {
			item, ok := s.readValue(d, depth+1, root)
			if !ok {
				return nil, false
			}
			items = append(items, item)
		}
		end, err := d.Token()
		return items, err == nil && end == json.Delim(']')
	case json.Delim('{'):
		if len(s.nodes) >= 2048 {
			return nil, false
		}
		node := make(map[string]any)
		s.nodes = append(s.nodes, node)
		if root {
			s.roots = append(s.roots, node)
		}
		for d.More() {
			name, err := d.Token()
			key, ok := name.(string)
			if err != nil || !ok {
				return nil, false
			}
			if _, duplicate := node[key]; duplicate {
				return nil, false
			}
			item, ok := s.readValue(d, depth+1, root && key == "@graph")
			if !ok {
				return nil, false
			}
			node[key] = item
		}
		end, err := d.Token()
		return node, err == nil && end == json.Delim('}')
	default:
		return token, true
	}
}
func typed(n map[string]any, t string) bool {
	for _, v := range values(n["@type"]) {
		if v == t || v == "https://schema.org/"+t || v == "http://schema.org/"+t {
			return true
		}
	}
	return false
}
func values(v any) []any {
	if v == nil {
		return nil
	}
	if a, ok := v.([]any); ok {
		return a
	}
	return []any{v}
}

// Resolve local JSON-LD references only. Never fetch an @id or a context.
func (s productScan) id(v any) string {
	if node, ok := v.(map[string]any); ok {
		v = node["@id"]
	}
	// A present empty @id denotes the base IRI. A missing field or a
	// non-string value must never assign that IRI to an anonymous node.
	raw, present := v.(string)
	base := s.base
	if base == nil {
		base = s.page
	}
	if !present || base == nil {
		return raw
	}
	if u, err := base.Parse(wireURL(raw)); err == nil {
		// Compare the same HTTP authority across pages and scripts while
		// keeping identifiers, non-default ports and queries distinct.
		if (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
			if host, err := crawler.NormalizeAuthority(u); err == nil {
				u.Host = host
			}
			if u.Path == "" {
				u.Path = "/"
			}
		}
		return u.String()
	}
	return raw
}

type productGraph struct {
	productScan
	byID map[string]map[string]any
}

func (g productGraph) resolve(v any) map[string]any {
	n, _ := v.(map[string]any)
	if id := g.id(v); id != "" && len(n) <= 1 {
		return g.byID[id]
	}
	return n
}

func (g productGraph) pageMatches(v any) bool {
	if g.page == nil {
		return true
	}
	node := g.resolve(v)
	if node["url"] != nil {
		v = node["url"]
	}
	id := g.id(v)
	if id == "" {
		return node != nil && node["url"] == nil
	}
	return id == g.page.String() || strings.HasPrefix(id, g.page.String()+"#")
}

func (g productGraph) pointsToPage(refs any) bool {
	for _, ref := range values(refs) {
		if g.pageMatches(ref) {
			return true
		}
	}
	return false
}

func productKey(field string, value any) string {
	data, _ := json.Marshal([2]any{field, value})
	return digest(data)
}

// Return a short diagnostic plus the identity of the observed violation.
// Only the selected entity contributes, never names, prices or suggestions.
func (g productGraph) match(n map[string]any, c Case) (string, string) {
	if n == nil {
		return "unknown", ""
	}
	if typed(n, "ProductGroup") {
		if n["productGroupID"] == nil {
			return "unknown", ""
		}
		if n["productGroupID"] != c.Product {
			return "different product", productKey("productGroupID", n["productGroupID"])[:24]
		}
		var variants []string
		incomplete := false
		for _, v := range values(n["hasVariant"]) {
			child := g.resolve(v)
			if !typed(child, "Product") || c.SKU != "" && child["sku"] == nil {
				incomplete = true
				continue
			}
			if c.SKU == "" || child["sku"] == c.SKU {
				return "main", ""
			}
			variants = append(variants, productKey("sku", child["sku"]))
		}
		if len(variants) == 0 || incomplete {
			return "unknown", ""
		}
		return "different product", evidenceSet(variants)
	}
	if !typed(n, "Product") {
		return "missing Product", ""
	}
	field, want := "productID", c.Product
	if c.SKU != "" {
		field, want = "sku", c.SKU
	} else if n[field] == nil {
		field = "sku"
	}
	id := n[field]
	if id == nil {
		return "unknown", ""
	}
	if id == want {
		return "main", ""
	}
	return "different product", productKey(field, id)[:24]
}

func (s productScan) result(c Case) (string, string) {
	if s.incomplete {
		return "unknown", ""
	}
	state, key := s.mainProduct(c)
	if len(s.invalid) > 0 {
		// An existing syntax error cannot excuse a lost or changed main
		// product. Ignore script order and unrelated valid fields.
		return "invalid JSON-LD", productKey("invalid", []string{evidenceSet(s.invalid), state, key})[:24]
	}
	return state, key
}

func (s productScan) mainProduct(c Case) (string, string) {
	g := productGraph{productScan: s, byID: map[string]map[string]any{}}
	for _, n := range s.nodes {
		if id := g.id(n); id != "" && len(n) > 1 {
			if g.byID[id] != nil {
				return "unknown", ""
			}
			g.byID[id] = n
		}
	}

	// Explicit page relationships outrank standalone nodes. Collect links
	// before matching so the order of JSON-LD scripts cannot change a pass.
	var explicit []map[string]any
	secondary := map[string]bool{}
	seenItems := map[string]bool{}
	for _, n := range s.nodes {
		if typed(n, "ItemList") {
			// A list position may wrap the product reference in an
			// untyped item object. Follow each named wrapper only once.
			for _, ref := range values(n["itemListElement"]) {
				if id := g.id(ref); id != "" {
					if seenItems[id] {
						continue
					}
					seenItems[id] = true
				}
				for _, item := range values(g.resolve(ref)["item"]) {
					if id := g.id(item); id != "" {
						secondary[id] = true
					}
				}
			}
		}
		if typed(n, "ItemList") || typed(n, "ListItem") || typed(n, "ProductGroup") || typed(n, "Product") {
			for _, key := range []string{"itemListElement", "item", "hasVariant", "isRelatedTo", "isSimilarTo"} {
				for _, ref := range values(n[key]) {
					if id := g.id(ref); id != "" {
						secondary[id] = true
					}
				}
			}
		}
		if typed(n, "WebPage") || typed(n, "ItemPage") || typed(n, "ProductPage") {
			current := g.pageMatches(n)
			for _, ref := range values(n["mainEntity"]) {
				if current {
					explicit = append(explicit, g.resolve(ref))
				} else if id := g.id(ref); id != "" {
					secondary[id] = true
				}
			}
		}
	}
	// Inline mainEntity objects were already selected above. Only inspect
	// independent graph entries for inverse links and implicit candidates.
	var fallback []map[string]any
	for _, n := range s.roots {
		if typed(n, "Product") || typed(n, "ProductGroup") {
			if g.pointsToPage(n["mainEntityOfPage"]) {
				explicit = append(explicit, n)
			}
			if n["mainEntityOfPage"] == nil && !secondary[g.id(n)] {
				fallback = append(fallback, n)
			}
		}
	}
	if len(explicit) == 0 {
		explicit = fallback
	}
	if len(explicit) == 0 {
		return "missing Product", ""
	}
	// A forward and an inverse link to the same node describe one entity.
	first := explicit[0]
	for _, other := range explicit[1:] {
		if g.id(first) == "" || g.id(first) != g.id(other) {
			return "unknown", ""
		}
	}
	// A forward selection and its inverse must agree. An entity can
	// describe multiple pages, provided one of them is the current page.
	if refs := first["mainEntityOfPage"]; refs != nil && !g.pointsToPage(refs) {
		return "unknown", ""
	}
	return g.match(first, c)
}
