package guard

import (
	"encoding/json"
	"net/url"
	"strings"
)

type productScan struct {
	nodes, roots     []map[string]any
	page, base       *url.URL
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
	s.visit(v, 0, true)
}
func (s *productScan) visit(v any, depth int, root bool) {
	s.visits++
	if s.limited || depth > 32 || s.visits > 12000 {
		s.limited = true
		return
	}
	switch x := v.(type) {
	case []any:
		for _, item := range x {
			s.visit(item, depth+1, root)
		}
	case map[string]any:
		if len(s.nodes) >= 2048 {
			s.limited = true
			return
		}
		s.nodes = append(s.nodes, x)
		if root {
			s.roots = append(s.roots, x)
		}
		for key, item := range x {
			s.visit(item, depth+1, root && key == "@graph")
		}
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
	if s.limited {
		return "unknown", ""
	}
	if s.invalid {
		return "invalid JSON-LD", ""
	}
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
	for _, n := range s.nodes {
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
			for _, ref := range values(n["mainEntityOfPage"]) {
				if g.pageMatches(ref) {
					explicit = append(explicit, n)
					break
				}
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
	return g.match(first, c)
}
