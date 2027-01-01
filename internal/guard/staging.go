package guard

import (
	"fmt"
	"strings"
)

// Closure records how a declared closed preview keeps crawlers out. Each field
// covers the whole preview. A single closed page remains an ordinary finding.
type Closure struct {
	Robots bool `json:",omitempty"` // robots.txt denies the root and every selected path.
	Meta   bool `json:",omitempty"` // Every page has a noindex meta tag.
	Header bool `json:",omitempty"` // Every page has a noindex response header.
	Host   bool `json:",omitempty"` // The preview links to itself instead of the public origin.
}

// Unread reports a scan that robots.txt stopped before the first page.
func (s Snapshot) Unread() bool {
	for _, f := range s.Pages {
		if f.Robots != "deny" || f.Status != 0 {
			return false
		}
	}
	return len(s.Pages) > 0
}

// previewView reads the same responses as if the preview were the public site.
type previewView struct {
	plan  *Plan
	pages []Facts
}

func (p *Plan) previewView(origin string) *previewView {
	own := *p
	own.Policy.PublicOrigin = origin
	return &previewView{plan: &own, pages: make([]Facts, len(p.Cases))}
}

// A reference belongs to the plan's origin when it names an inventory case or
// an unlisted path. Every other bracketed value is foreign, relative or invalid.
func onOrigin(ref string) bool {
	return ref != "" && (!strings.HasPrefix(ref, "[") || strings.HasPrefix(ref, "[unlisted "))
}

func (f Facts) references() []string {
	refs := append([]string{f.Location}, f.Canonical...)
	refs = append(refs, f.Header...)
	for _, ref := range f.Alternates {
		refs = append(refs, ref)
	}
	return refs
}

func (f Facts) ownLinks() int {
	n := 0
	for _, ref := range f.references() {
		if onOrigin(ref) {
			n++
		}
	}
	return n
}

// closure compares both readings of the preview. Relative redirects count in
// both, so only absolute links decide which address the preview uses. A mix of
// public and preview addresses is a defect and keeps the strict reading.
func (v *previewView) closure(public []Facts, blanket bool) *Closure {
	c := Closure{Robots: blanket, Meta: true, Header: true}
	pages, toPublic, toPreview := 0, 0, 0
	for i, f := range public {
		c.Robots = c.Robots && f.Robots == "deny"
		relative := 0
		if onOrigin(f.Location) && onOrigin(v.pages[i].Location) {
			relative = 1
		}
		toPublic += f.ownLinks() - relative
		toPreview += v.pages[i].ownLinks() - relative
		if f.Status != 200 || !f.HTML || f.Problem != "" {
			continue
		}
		pages++
		c.Meta = c.Meta && strings.HasPrefix(f.Index, "meta")
		c.Header = c.Header && strings.HasSuffix(f.Index, "header noindex")
	}
	// One page cannot show whether noindex covers the preview or just itself.
	if pages < 2 {
		c.Meta, c.Header = false, false
	}
	c.Host = toPreview > 0 && toPublic == 0
	if c == (Closure{}) {
		return nil
	}
	return &c
}

// noindex removes the site-wide sources and returns what a page adds itself.
func (c *Closure) noindex(observed string) string {
	meta := strings.HasPrefix(observed, "meta") && !c.Meta
	header := strings.HasSuffix(observed, "header noindex") && !c.Header
	switch {
	case meta && header:
		return "meta + header noindex"
	case meta:
		return "meta noindex"
	case header:
		return "header noindex"
	}
	return ""
}

func (c *Closure) notes(deferred int) []string {
	if c == nil {
		return nil
	}
	var out []string
	if c.Robots {
		out = append(out, "robots.txt closes the whole staging site.")
	}
	if c.Meta || c.Header {
		out = append(out, "Every staging page has noindex.")
	}
	if c.Host {
		out = append(out, "Staging links use the staging address. Only their paths were compared.")
	}
	if deferred > 0 {
		out = append(out, fmt.Sprintf("Checks left for the live site: %d.", deferred))
	}
	return append(out, "Repeat the check on the live site right after the release.")
}
