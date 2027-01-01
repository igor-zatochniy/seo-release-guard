package guard

import (
	"net/url"
	"testing"
)

func TestMainProductRelationships(t *testing.T) {
	page, _ := url.Parse("https://shop.example/item/")
	for _, tc := range []struct{ name, raw, sku, want string }{
		{"recommendation cannot replace main", `{"@graph":[
			{"@type":"WebPage","@id":"https://shop.example/item/","mainEntity":{"@type":"Product","productID":"p2"}},
			{"@type":"ItemList","itemListElement":[{"@type":"Product","productID":"p1"}]}]}`, "", "different product"},
		{"correct with recommendations", `[{"@type":"Product","productID":"p1"},
			{"@type":"ItemList","itemListElement":[{"@type":"Product","productID":"p2"}]}]`, "", "main"},
		{"recommendations alone", `{"@type":"ItemList","itemListElement":[{"@type":"ListItem",
			"item":{"@type":"Product","productID":"p1"}}]}`, "", "missing Product"},
		{"list references", `{"@graph":[{"@id":"#offer","@type":"Product","productID":"p1"},
			{"@type":"ItemList","itemListElement":[{"@type":"ListItem","item":{"@id":"#offer"}}]}]}`, "", "missing Product"},
		{"forward and inverse", `{"@graph":[{"@type":"ItemPage","@id":"#page","mainEntity":{"@id":"#a"}},
			{"@type":"Product","@id":"https://shop.example/item/#a","mainEntityOfPage":{"@id":"#page"},"productID":"p1"},
			{"@type":"Product","productID":"p2"}]}`, "", "main"},
		{"inline inverse", `{"@type":"WebPage","@id":"#page","mainEntity":{"@type":"Product",
			"productID":"p1","mainEntityOfPage":{"@id":"#page"}}}`, "", "main"},
		{"inverse only", `[{"@type":"Product","productID":"p1"},
			{"@type":"Product","productID":"p2","mainEntityOfPage":"https://shop.example/item/"}]`, "", "different product"},
		{"wrong page", `{"@type":"Product","productID":"p1","mainEntityOfPage":"https://shop.example/other/"}`, "", "missing Product"},
		{"contradictory inline page", `{"@type":"WebPage","mainEntity":{"@type":"Product","productID":"p1","mainEntityOfPage":"/elsewhere"}}`, "", "unknown"},
		{"contradictory graph page", `[{"@type":"WebPage","mainEntity":{"@id":"#p"}},
			{"@id":"#p","@type":"Product","productID":"p1","mainEntityOfPage":{"@id":"#other"}},
			{"@type":"WebPage","@id":"#other","url":"/elsewhere"}]`, "", "unknown"},
		{"multiple related pages", `{"@type":"WebPage","mainEntity":{"@type":"Product","productID":"p1","mainEntityOfPage":["/elsewhere","/item/"]}}`, "", "main"},
		{"untyped list entry", `[{"@type":"ItemList","itemListElement":[{"position":1,"item":{"@id":"#p"}}]},
			{"@id":"#p","@type":"Product","productID":"p1"}]`, "", "missing Product"},
		{"referenced list entry", `[{"@type":"ItemList","itemListElement":{"@id":"#entry"}},
			{"@id":"#p","@type":"Product","productID":"p1"},{"@id":"#entry","item":{"@id":"#p"}}]`, "", "missing Product"},
		{"explicit selection beats list", `[{"@type":"ItemList","itemListElement":[{"item":{"@id":"#p"}}]},
			{"@id":"#p","@type":"Product","productID":"p1"},{"@type":"WebPage","mainEntity":{"@id":"#p"}}]`, "", "main"},
		{"foreign main", `[{"@type":"WebPage","url":"https://shop.example/other/","mainEntity":{"@id":"#other"}},
			{"@type":"Product","@id":"#other","productID":"p1"}]`, "", "missing Product"},
		{"unresolved reference", `[{"@type":"WebPage","mainEntity":{"@id":"#lost"}},
			{"@type":"Product","productID":"p1"}]`, "", "unknown"},
		{"conflicting products", `[{"@type":"Product","productID":"p2"},{"@type":"Product","productID":"p1"}]`, "", "unknown"},
		{"conflicting identifiers", `{"@type":"Product","productID":"p2","sku":"p1"}`, "", "different product"},
		{"matching variant", `{"@graph":[{"@type":"ProductGroup","productGroupID":"p1","hasVariant":{"@id":"#v"}},
			{"@id":"#v","@type":"Product","sku":"A"}]}`, "A", "main"},
		{"wrong group", `{"@type":"ProductGroup","productGroupID":"p2","hasVariant":{"@type":"Product","sku":"A"}}`, "A", "different product"},
		{"wrong variant", `{"@type":"ProductGroup","productGroupID":"p1","hasVariant":{"@type":"Product","sku":"B"}}`, "A", "different product"},
		{"duplicate node ID", `[{"@id":"#a","@type":"Product","productID":"p1"},
			{"@id":"#a","@type":"Product","productID":"p2"}]`, "", "unknown"},
		{"empty ID aliases a full ID", `[{"@id":"","@type":"WebPage"},
			{"@id":"https://shop.example/item/","@type":"Product","productID":"p1"}]`, "", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := productScan{page: page}
			s.collect([]byte(tc.raw))
			if got, _ := s.result(Case{Product: "p1", SKU: tc.sku}); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMainEntityAcrossScripts(t *testing.T) {
	scripts := []string{`{"@type":"WebPage","mainEntity":{"@id":"#p"}}`,
		`{"@id":"#p","@type":"Product","productID":"p1"}`, `{"@type":"Product","productID":"p2"}`}
	for i := range scripts {
		var s productScan
		for j := range scripts {
			s.collect([]byte(scripts[(i+j)%len(scripts)]))
		}
		if got, _ := s.result(Case{Product: "p1"}); got != "main" {
			t.Fatal(got)
		}
	}
}
