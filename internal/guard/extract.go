package guard

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/igor-zatochniy/seo-release-guard/internal/crawler"
	"github.com/igor-zatochniy/seo-release-guard/internal/international"
	whatwg "github.com/nlnwa/whatwg-url/url"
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
	InvalidLangHash                      string `json:",omitempty"`
	Links                                int
	LinksLimited                         bool `json:",omitempty"`
	FirstSKU                             string
	SKUHash                              string `json:",omitempty"`
	Marker                               bool
	Product                              string
	ProductHash                          string `json:",omitempty"`
}

// Each input is a fixed-width digest. Sorting preserves multiplicity while
// keeping DOM order and arbitrary, potentially private values out of reports.
func evidenceSet(keys []string) string {
	if len(keys) == 0 {
		return ""
	}
	slices.Sort(keys)
	return digest([]byte(strings.Join(keys, "")))[:24]
}

const conflictingAlternate = "[conflicting targets "

func withoutBOM(r io.Reader) *bufio.Reader {
	decoded := bufio.NewReader(r)
	if prefix, _ := decoded.Peek(3); bytes.Equal(prefix, []byte{0xef, 0xbb, 0xbf}) {
		_, _ = decoded.Discard(3)
	}
	return decoded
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
	if s == "" || strings.ContainsAny(s, "\\\r\n\t ") {
		return nil, false
	}
	u, e := url.Parse(wireURL(s))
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

// Navigation follows browser URL rules. Never use these permissive results
// as fetch targets or to validate canonical, alternate or HTTP references.
func documentBase(page *url.URL, href string) (*whatwg.Url, error) {
	doc, err := whatwg.Parse(page.String())
	if err != nil || href == "" {
		return doc, err
	}
	base, err := doc.Parse(href)
	if err != nil {
		// Relative links cannot resolve against a malformed base in Chrome.
		// Absolute HTTP(S) links remain usable.
		return whatwg.Parse("about:blank")
	}
	if base.Scheme() == "data" || base.Scheme() == "javascript" {
		return doc, nil
	}
	return base, nil
}

func (p *Plan) skuLinks(f *Facts, base *whatwg.Url, origin string, hrefs []string) {
	// A long document base can be expanded for every short relative
	// link. Bound that amplification independently of the HTML byte limit.
	const budget = 64 << 20
	remaining, baseSize := budget, len(base.Href(true))
	pending := hrefs[:0]
	for _, href := range hrefs {
		if base.Query() == "" && !strings.Contains(href, "?") {
			continue
		}
		remaining -= baseSize + len(href)
		if remaining < 0 {
			f.LinksLimited = true
			return
		}
		pending = append(pending, href)
	}
	var keys []string
	for _, href := range pending {
		u, err := base.Parse(href)
		if err != nil || u.Query() == "" {
			continue
		}
		if dest := u.Scheme() + "://" + u.Host(); dest != p.Policy.PublicOrigin && dest != origin {
			continue
		}
		if !u.SearchParams().Has("sku") {
			continue
		}
		path := wireURL(u.Pathname() + u.Search())
		keys = append(keys, digest([]byte(path)))
		// Pick a stable public example, independent of anchor order.
		example := "[unlisted SKU]"
		if _, listed := p.ByPath[path]; listed {
			example = safePath(path)
		}
		if f.FirstSKU == "" || example < f.FirstSKU {
			f.FirstSKU = example
		}
	}
	f.Links, f.SKUHash = len(keys), evidenceSet(keys)
}

// ref never rewrites an absolute preview canonical into a production URL.
// Persist references by inventory ID so arbitrary query values cannot reach logs.
func (p *Plan) ref(base *url.URL, s string, absolute bool) string {
	// Unicode spaces such as U+00A0 can be part of the path or make
	// an apparent absolute URL relative. Keep them in the evidence.
	s = strings.Trim(s, htmlWhitespace)
	u, ok := resolved(base, s)
	if !ok || strings.Contains(s, "#") {
		return "[invalid URL " + digest([]byte(s))[:24] + "]"
	}
	if absolute {
		v, _ := url.Parse(wireURL(s))
		if !v.IsAbs() {
			return "[relative URL " + digest([]byte(u.String()))[:24] + "]"
		}
	}
	if u.Scheme+"://"+u.Host != p.Policy.PublicOrigin {
		return "[wrong origin " + digest([]byte(u.String()))[:24] + "]"
	}
	if c, yes := p.ByPath[u.RequestURI()]; yes {
		return c.ID
	}
	return "[unlisted " + digest([]byte(u.RequestURI()))[:24] + "]"
}
func (p *Plan) target(ref string) string {
	if c, ok := p.ByID[ref]; ok {
		return p.Display(c.Path)
	}
	return ref
}

// A listed ID can point to a new URL after an inventory edit. Bind only
// the affected links to their exact paths. Unlisted refs are already opaque.
func (p *Plan) referenceKey(ref string) string {
	if c, ok := p.ByID[ref]; ok {
		return digest([]byte(c.Path))
	}
	return ref
}

func (p *Plan) referenceKeys(refs []string) []string {
	keys := slices.Clone(refs)
	for i, ref := range keys {
		keys[i] = p.referenceKey(ref)
	}
	return keys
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

// HTML uses only these five characters for whitespace. A non-breaking
// space starts body text and does not separate link relation tokens.
const htmlWhitespace = " \t\n\f\r"

func hasToken(value, token string) bool {
	for _, part := range strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune(htmlWhitespace, r) }) {
		if strings.EqualFold(part, token) {
			return true
		}
	}
	return false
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
	// Keep BOM-based charset detection, then strip only the leading marker
	// from the decoded stream. A later U+FEFF is ordinary document text.
	z := html.NewTokenizer(withoutBOM(reader))
	z.SetMaxBuf(1 << 20)
	base, _ := url.Parse(p.Policy.PublicOrigin + c.Path)
	head, inert, script := true, 0, false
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
	headerNoindex := f.Index == "header noindex"
	f.Alternates = map[string]string{}
	var conflicts map[string][]string
	var invalidLang map[string]bool
	products := productScan{page: base}
	var hrefs []string
	var navigation *whatwg.Url
	for {
		tt := z.Next()
		// The tokenizer emits no TextToken for an empty data block.
		// Count it just like a whitespace-only JSON-LD script.
		if script && tt != html.TextToken {
			products.collect(nil)
			script = false
		}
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
			} else if head && rawText == "" && len(bytes.Trim(b, htmlWhitespace)) != 0 {
				head = false
			}
			continue
		}
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken && tt != html.EndTagToken {
			continue
		}
		t := z.Token()
		name := t.Data
		// Starting foreign content implicitly closes the HTML head. Process
		// that transition before skipping the subtree, except inside templates.
		if head && inert == 0 {
			if tt == html.EndTagToken {
				if name == "head" || name == "body" || name == "html" || name == "br" {
					head = false
				}
			} else if !slices.Contains([]string{"html", "head", "link", "script", "style", "meta", "base", "noscript", "title", "noframes", "basefont", "bgsound", "template"}, name) {
				head = false
			}
		}
		if name == "template" || name == "svg" || name == "math" {
			if tt == html.EndTagToken {
				inert = max(0, inert-1)
			} else if tt == html.StartTagToken || name == "template" {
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
			continue
		}
		if name == "script" || name == "style" || name == "title" || name == "noscript" || name == "noframes" {
			rawText = name
		}
		a := map[string]string{}
		for _, v := range t.Attr {
			if _, ok := a[v.Key]; !ok {
				if v.Key == "data-seo-page" || v.Key == "rel" || v.Key == "href" {
					a[v.Key] = v.Val
				} else {
					a[v.Key] = strings.TrimSpace(v.Val)
				}
			}
		}
		if c.Marker != "" && a["data-seo-page"] == c.Marker {
			f.Marker = true
		}
		switch name {
		case "base":
			// Only the first base with an href applies, even when empty.
			// Resolve all navigation links after parsing the document.
			if href, present := a["href"]; present && navigation == nil {
				navigation, e = documentBase(products.page, href)
				if e != nil {
					f.Problem = "invalid document URL"
					return
				}
				if parsed, err := url.Parse(navigation.Href(true)); err == nil {
					base = parsed
				} else {
					products.incomplete = true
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
					if invalidLang == nil {
						invalidLang = make(map[string]bool)
					}
					ref := p.ref(base, a["href"], true)
					key := digest([]byte(lang + "\x00" + p.referenceKey(ref)))
					if !invalidLang[key] && len(invalidLang) >= 128 {
						f.LangProblem = "limit"
						continue
					}
					invalidLang[key] = true
					if f.LangProblem == "" {
						f.LangProblem = "invalid language"
					}
					continue
				}
				ref := p.ref(base, a["href"], true)
				prev, seen := f.Alternates[lang]
				if !seen && len(f.Alternates) >= 128 {
					f.LangProblem = "limit"
					continue
				}
				if seen && prev != ref {
					if conflicts == nil {
						conflicts = make(map[string][]string)
					}
					conflicts[lang] = append(conflicts[lang], ref)
					if f.LangProblem != "limit" {
						f.LangProblem = "conflicting targets"
					}
					continue
				}
				f.Alternates[lang] = ref
			}
		case "meta":
			if (strings.EqualFold(a["name"], "robots") || strings.EqualFold(a["name"], "googlebot")) && directives(a["content"], false) {
				f.Index = "meta noindex"
				if headerNoindex {
					f.Index = "meta + header noindex"
				}
			}
		case "script":
			typ, _, _ := mime.ParseMediaType(a["type"])
			script = typ == "application/ld+json"
		case "a", "area":
			if href, present := a["href"]; present {
				hrefs = append(hrefs, href)
			}
		}
	}
	f.HTML = true
	for lang, targets := range conflicts {
		targets = p.referenceKeys(append(targets, f.Alternates[lang]))
		slices.Sort(targets)
		data, _ := json.Marshal(slices.Compact(targets))
		f.Alternates[lang] = conflictingAlternate + digest(data)[:24] + "]"
	}
	f.InvalidLangHash = evidenceSet(slices.Collect(maps.Keys(invalidLang)))
	if len(hrefs) > 0 {
		if navigation == nil {
			navigation, e = documentBase(products.page, "")
			if e != nil {
				f.Problem = "invalid document URL"
				return
			}
		}
		p.skuLinks(f, navigation, origin, hrefs)
	}
	// Relative references use the document base. Page identity still
	// belongs to the original public URL even when a base tag is present.
	products.base = base
	f.Product, f.ProductHash = products.result(c)
}

func (p *Plan) canon(f Facts, c Case) (state, actual string) {
	if f.CanonUnknown {
		return "unknown", "incomplete canonical evidence"
	}
	// Waivers use the exact reported value. Bind any lossy description
	// to all observed HTML and HTTP references, including their counts.
	defer func() {
		if state != "fail" {
			return
		}
		var exactPath string
		if len(f.Canonical) == 1 {
			exactPath = p.ByID[f.Canonical[0]].Path
		}
		if len(f.Canonical) > 1 || len(f.Header) > 0 || exactPath != "" && actual != exactPath {
			data, _ := json.Marshal([2][]string{p.referenceKeys(f.Canonical), p.referenceKeys(f.Header)})
			actual += " [evidence " + digest(data)[:24] + "]"
		}
	}()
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
