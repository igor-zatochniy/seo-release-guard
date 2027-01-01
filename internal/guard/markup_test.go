package guard

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestHeadTextAndRelationTokens(t *testing.T) {
	p := singlePage(t, "/", "  - {id: CAN, check: canonical, expect: self}\n")
	snap := func(prefix, separator string) Snapshot {
		tags := prefix + `<link rel="alternate` + separator + `canonical" href="https://shop.example/" hreflang="uk">`
		return parsedSnapshot(t, p, map[string]string{"p": tags})
	}
	clean := snap("", " ")
	for _, tc := range []struct {
		name, prefix, separator string
		valid                   bool
	}{
		{"html spaces", " \t\r\n\f", "\f", true},
		{"nonbreaking space", "&nbsp;", " ", false},
		{"em space", "\u2003", " ", false},
		{"vertical tab", "\v", " ", false},
		{"embedded BOM", "&#xFEFF;", " ", false},
		{"noframes content", "<noframes>fallback <p>message</p></noframes>", " ", true},
		{"after noframes", "<noframes>fallback</noframes>text", " ", false},
		{"template", "<template><p>text</p></template>", "\t", true},
		{"invalid separator", "", "&nbsp;", false},
		{"vertical separator", "", "\v", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := snap(tc.prefix, tc.separator)
			r := p.Evaluate(clean, s, time.Now())
			if (r.Code == 0) != tc.valid || (s.Pages["p"].Alternates["uk"] == "p") != tc.valid {
				t.Fatal(r.Summary(), s.Pages["p"].Alternates)
			}
		})
	}
	for _, rel := range []string{"canonical&nbsp;", "&nbsp;canonical", "canoni\u2003cal"} {
		s := parsedSnapshot(t, p, map[string]string{"p": `<link rel="` + rel + `" href="https://shop.example/">`})
		if r := p.Evaluate(clean, s, time.Now()); r.Code != 1 {
			t.Errorf("accepted %s", rel)
		}
	}
}

func TestURLAttributeWhitespace(t *testing.T) {
	p := singlePage(t, "/", "  - {id: CAN, check: canonical, expect: self}\n  - {id: LINKS, check: links, expect: no_sku}\n")
	page := func(href, links string) Snapshot {
		tags := `<link rel="canonical alternate" hreflang="uk" href="` + href + `">` + links
		return parsedSnapshot(t, p, map[string]string{"p": tags})
	}
	const home = "https://shop.example/"
	base := page(home, "")
	for _, tc := range []struct {
		href string
		ok   bool
	}{
		{" \t" + home + "\r\n", true},
		{"&nbsp;" + home, false}, {home + "&#x2003;", false},
		{"&#x2003;" + home, false}, {home + "&nbsp;", false},
	} {
		s := page(tc.href, "")
		result := p.Evaluate(base, s, time.Now())
		if (result.Code == 0) != tc.ok || (s.Pages["p"].Alternates["uk"] == "p") != tc.ok {
			t.Errorf("href %q: %+v", tc.href, result.Rows[1])
		}
	}
	for _, tc := range []struct {
		tags  string
		count int
	}{
		{`<a href="&nbsp;https://other.example/?sku=A">A</a>`, 1},
		{`<area href="&#x2003;https://other.example/?sku=A">`, 1},
		{`<base href="&nbsp;https://other.example/"><a href="?sku=A">A</a>`, 1},
		{`<a href=" https://other.example/?sku=A ">A</a>`, 0},
		{`<base href=" https://other.example/ "><a href="?sku=A">A</a>`, 0},
	} {
		if got := page(home, tc.tags).Pages["p"].Links; got != tc.count {
			t.Errorf("%s: got %d SKU links, want %d", tc.tags, got, tc.count)
		}
	}
}

func TestEmptyProductScript(t *testing.T) {
	p := singlePage(t, "/item/", "  - {id: PRODUCT, check: product, expect: main, mode: no_regression}\n")
	const open = `<script type="application/ld+json">`
	const empty = open + "</script>"
	const good = open + `{"@type":"Product","productID":"p1"}</script>`
	page := func(tags string) Snapshot {
		return parsedSnapshot(t, p, map[string]string{"p": tags})
	}
	for _, tags := range []string{empty + good, good + empty, empty + good + empty} {
		if r := p.Evaluate(page(good), page(tags), time.Now()); r.Code != 1 || r.Regressions != 1 {
			t.Errorf("empty data block ignored: %+v", r.Rows[1])
		}
	}
	checkException(t, p, page(good+empty), page(empty+good), page(good+empty+empty))
	if r := p.Evaluate(page(good), page(good+"<script></script><template>"+empty+"</template>"), time.Now()); r.Code != 0 {
		t.Fatal(r.Summary())
	}
}

func TestPageMarkerIsExact(t *testing.T) {
	csv := CSVHeader + "\np,page,/,200,,,,,,,,,catalog\n"
	p, err := Parse([]byte(auditPolicy+"  - {id: MARK, check: marker, expect: present}\n"), []byte(csv))
	if err != nil {
		t.Fatal(err)
	}
	page := func(marker string) Snapshot {
		return parsedSnapshot(t, p, map[string]string{"p": `<div data-seo-page="` + marker + `"></div>`})
	}
	base := page("catalog")
	for _, marker := range []string{" catalog", "catalog ", "&nbsp;catalog", "catalog\t", "Catalog"} {
		if r := p.Evaluate(base, page(marker), time.Now()); r.Code != 2 {
			t.Errorf("accepted %q", marker)
		}
	}
	if r := p.Evaluate(base, page("cata&#108;og"), time.Now()); r.Code != 0 {
		t.Fatal(r.Summary())
	}
}

func TestProductURLIdentity(t *testing.T) {
	page, _ := url.Parse("https://shop.example/item/")
	const recommended = `{"@type":"Product","productID":"p1"}`
	for _, tc := range []struct {
		name, ref string
		current   bool
	}{
		{"upper", "https://SHOP.EXAMPLE/item/", true},
		{"default port", "https://shop.example:443/item/#web", true},
		{"relative", "./#page", true},
		{"different port", "https://shop.example:444/item/", false},
		{"different scheme", "http://shop.example/item/", false},
		{"different path", "https://shop.example/ITEM/", false},
		{"different query", "https://shop.example/item/?sku=A", false},
		{"different host", "https://other.example/item/", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, tmpl := range []string{
				`{"@type":"WebPage","url":%q,"mainEntity":{"@type":"Product","productID":"p2"}}`,
				`{"@type":"Product","productID":"p2","mainEntityOfPage":{"@id":%q}}`,
			} {
				s := productScan{page: page}
				s.collect([]byte("[" + recommended + "," + fmt.Sprintf(tmpl, tc.ref) + "]"))
				want := "main"
				if tc.current {
					want = "different product"
				}
				if state, _ := s.result(Case{Product: "p1"}); state != want {
					t.Errorf("%s: got %s, want %s", tmpl, state, want)
				}
			}
		})
	}
	s := productScan{page: page}
	s.collect([]byte(`{"@type":"WebPage","mainEntity":{"@id":"https://SHOP.example:443/item/#p"}}`))
	s.collect([]byte(`{"@type":"Product","@id":"#p","productID":"p1"}`))
	if state, _ := s.result(Case{Product: "p1"}); state != "main" {
		t.Fatalf("unresolved cross-script reference: %s", state)
	}
	root, _ := url.Parse("https://shop.example/")
	s = productScan{page: root}
	s.collect([]byte(`{"@type":"Product","mainEntityOfPage":"https://shop.example","productID":"p1"}`))
	if state, _ := s.result(Case{Product: "p1"}); state != "main" {
		t.Fatalf("empty authority path: %s", state)
	}
}

func TestProductAmbiguousMembers(t *testing.T) {
	p := singlePage(t, "/item/", "  - {id: PRODUCT, check: product, expect: main}\n")
	page := func(raw string) Snapshot {
		return parsedSnapshot(t, p, map[string]string{"p": `<script type="application/ld+json">` + raw + "</script>"})
	}
	clean := page(`{"@type":"Product","productID":"p1"}`)
	for _, test := range []string{
		`{"@type":"Product","productID":"private-other","productID":"p1"}`,
		`{"@type":"Product","productID":"p1","productID":"private-other"}`,
		`{"@type":"Product","productID":"private-other","product\u0049D":"p1"}`,
		`{"@type":"Offer","@type":"Product","productID":"p1"}`,
		`{"@type":"WebPage","mainEntity":{"@type":"Product","productID":"private-other","productID":"p1"}}`,
		`{"@type":"ProductGroup","productGroupID":"p1","hasVariant":[{"@type":"Product","sku":"a","sku":"b"}]}`,
	} {
		s := page(test)
		r := p.Evaluate(clean, s, time.Now())
		if r.Code != 2 || r.Rows[1].Decision != "unknown" {
			t.Errorf("ambiguous member: %+v", r.Rows[1])
		}
		data, _ := json.Marshal([]any{s, r})
		if strings.Contains(string(data), "private-") {
			t.Fatal("raw JSON-LD persisted")
		}
	}
	if r := p.Evaluate(clean, page(`[{"@type":"Product","productID":"p1"},{"@type":"ItemList","itemListElement":[{"@type":"Product","productID":"p2"}]}]`), time.Now()); r.Code != 0 {
		t.Fatal(r.Summary())
	}
}

func TestMalformedProductEvidence(t *testing.T) {
	p := singlePage(t, "/item/", "  - {id: PDP, check: product, expect: main, mode: no_regression}\n")
	const broken = `<script type="application/ld+json">{"private-code":</script>`
	const good = `<script type="application/ld+json">{"@type":"Product","productID":"p1"}</script>`
	page := func(script string) Snapshot { return parsedSnapshot(t, p, map[string]string{"p": script}) }
	original := page(broken + good)
	same := page(strings.Replace(good, `"p1"`, `"p1","name":"new"`, 1) + broken)
	for _, change := range []string{broken, broken + strings.Replace(good, "p1", "private-other", 1), strings.Replace(broken, "code", "new", 1) + good, broken + broken + good} {
		checkException(t, p, original, same, page(change))
	}
	if r := p.Evaluate(original, page(good), time.Now()); r.Code != 0 || r.Fixed != 1 {
		t.Fatal(r.Summary())
	}
}

func TestProductReaderLimits(t *testing.T) {
	for name, raw := range map[string]string{
		"depth":  strings.Repeat("[", 33) + "0" + strings.Repeat("]", 33),
		"nodes":  "[" + strings.Repeat("{},", 2048) + "{}]",
		"values": "[" + strings.Repeat("0,", 12000) + "0]",
	} {
		t.Run(name, func(t *testing.T) {
			var s productScan
			s.collect([]byte(`{"@type":"Product","productID":"p1"}`))
			s.collect([]byte(raw))
			if state, _ := s.result(Case{Product: "p1"}); state != "unknown" {
				t.Fatalf("incomplete graph produced %s", state)
			}
		})
	}
}

func FuzzProductScripts(f *testing.F) {
	for _, sample := range []string{
		`{"@type":"Product","productID":"p1"}`,
		`{"@type":"Product","productID":null,"product\u0049D":"p1"}`,
		`{"@graph":[{"@type":"WebPage","mainEntity":{"@id":"#item"}}]}`,
		`{"@type":"ProductGroup","hasVariant":[1,null,{}]}`,
		`{"@type":"Product"`,
	} {
		f.Add(sample)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		if len(raw) > 8192 {
			return
		}
		page, _ := url.Parse("https://shop.example/item/")
		s := productScan{page: page}
		s.collect([]byte(raw))
		state, key := s.result(Case{Product: "p1"})
		if !json.Valid([]byte(raw)) && state != "invalid JSON-LD" {
			t.Fatalf("malformed script yielded %q", state)
		}
		if (state == "invalid JSON-LD" || state == "different product") != (len(key) == 24) {
			t.Fatalf("unexpected evidence for %q", state)
		}
	})
}
