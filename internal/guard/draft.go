package guard

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

const maxDiscovered = 500000

// Finding is a live page that needs a decision from the person who reviews
// the contract.
type Finding struct{ Path, Reason string }

// Draft is a starting contract built from the live site. It describes what the
// site does today and still has to be reviewed.
type Draft struct {
	YAML, CSV []byte
	Plan      *Plan
	Found     int       // Unique sitemap pages before selection.
	Skipped   []Finding // Left out because the live site does not serve them with 200.
	Existing  []Finding // In the contract, with a defect that the live site already has.
	Forgotten []Finding // Sitemap pages from moving folders without a row in the table.
	Table     []TableIssue
	Sitemaps  []string
}

// NewDraft reads the sitemap, selects up to limit pages across page types and
// scans each of them once on the live site. Every row of the redirect table
// comes on top of that selection.
func NewDraft(ctx context.Context, origin string, sitemaps []string, limit int, moves Moves, o Options) (*Draft, error) {
	if limit < 1 || limit > 10000 {
		return nil, errors.New("pages must be between 1 and 10000")
	}
	origin, err := Origin(origin)
	if err != nil {
		return nil, err
	}
	o.Closed, o.AmbiguousHeaders, o.BrowserScript = false, false, ""
	d := &Draft{Table: moves.Issues}
	paths, err := d.discover(ctx, origin, sitemaps, o)
	if err != nil {
		return nil, err
	}
	d.Found = len(paths)
	cases := make([]Case, 0, limit)
	used, ids := map[string]bool{}, map[string]string{}
	nameSections(paths)
	add := func(page foundPage) {
		if ids[page.path] == "" {
			ids[page.path] = caseID(page.path, used)
			cases = append(cases, Case{ID: ids[page.path], Role: page.role, Path: page.path, Status: 200})
		}
	}
	known := make(map[string]foundPage, len(paths))
	for _, page := range paths {
		known[page.path] = page
	}
	live := func(path string) foundPage {
		if page, ok := known[path]; ok {
			return page
		}
		return foundPage{path, pageRole("", path)}
	}
	inTable, byOld := map[string]bool{}, map[string]Move{}
	for _, m := range moves.Rows {
		inTable[m.Old] = true
		if m.New != m.Old {
			byOld[m.Old] = m
		}
		if _, ok := known[m.New]; ok {
			inTable[m.New] = true
		}
	}
	forgotten := moves.uncovered(paths)
	for _, page := range forgotten {
		inTable[page.path] = true
		d.Forgotten = append(d.Forgotten, Finding{safePath(page.path), "no row in the table"})
	}
	rest := slices.DeleteFunc(slices.Clone(paths), func(page foundPage) bool { return inTable[page.path] && page.path != "/" })
	for _, page := range selectPages(rest, limit) {
		add(page)
	}
	for _, page := range forgotten {
		add(page)
	}
	for _, m := range moves.Rows {
		add(live(m.Old))
		if page, ok := known[m.New]; ok && byOld[m.New].Old == "" {
			add(page)
		}
	}
	// The first contract asks every page for a healthy answer. The live
	// answers then show which expectations the site does not meet today.
	p, err := d.render(origin, cases, nil)
	if err != nil {
		return nil, err
	}
	today, err := p.Scan(ctx, origin, "", o)
	if err != nil {
		return nil, err
	}
	var kept, leaving []Case
	for _, c := range cases {
		f := today.Pages[c.ID]
		reason := ""
		switch {
		case f.Problem == "time budget exhausted":
			return nil, errors.New("the live site did not answer in time, raise --deadline or lower --pages")
		case f.Problem != "":
			reason = f.Problem
		case f.Status >= 300 && f.Status < 400:
			reason = fmt.Sprintf("HTTP %d → %s", f.Status, p.target(f.Location))
		case f.Status != 200:
			reason = fmt.Sprintf("HTTP %d", f.Status)
		}
		if m, ok := byOld[c.Path]; ok {
			// The redirect is checked either way. A dead address often means
			// a typing error, so the table still needs another look.
			if f.Status >= 300 && f.Status < 400 {
				reason = fmt.Sprintf("already redirects, HTTP %d", f.Status)
			}
			if reason != "" {
				d.Table = append(d.Table, TableIssue{m.Row, m.Old, m.New, "the live site does not open the old address: " + reason})
			}
			leaving = append(leaving, c)
			continue
		}
		if reason != "" {
			d.Skipped = append(d.Skipped, Finding{safePath(c.Path), reason})
			continue
		}
		// Flat addresses say nothing about the page type. Product markup does.
		if c.Role == "page" && !slices.Contains([]string{"", "unknown", "missing Product", "invalid JSON-LD"}, f.Product) {
			c.Role = "product"
		}
		kept = append(kept, c)
	}
	if len(kept) == 0 && len(leaving) == 0 {
		return nil, fmt.Errorf("no live page answered with HTTP 200, first answer: %s", d.Skipped[0].Reason)
	}
	failing := map[string]bool{}
	for _, r := range p.Policy.Rules[1:] {
		pages := kept
		if r.Check == "robots" {
			pages = append(slices.Clone(kept), leaving...)
		}
		for _, c := range pages {
			if got := p.observe(today, r, c); got.state != "pass" {
				failing[r.ID] = true
				reason, _, _ := strings.Cut(got.actual, " [evidence ")
				d.Existing = append(d.Existing, Finding{safePath(c.Path), r.Check + ": " + reason})
			}
		}
	}
	open := map[string]bool{}
	for _, c := range kept {
		open[c.Path] = true
	}
	var fresh []Case
	for _, c := range leaving {
		m := byOld[c.Path]
		c.Role, c.Status = "moved", m.Status
		if m.New == "" {
			c.Role = "removed"
		} else {
			if !open[m.New] {
				open[m.New] = true
				if ids[m.New] == "" {
					ids[m.New] = caseID(m.New, used)
				}
				fresh = append(fresh, Case{ID: ids[m.New], Role: "new", Path: m.New, Status: 200})
			}
			c.Redirect = ids[m.New]
		}
		kept = append(kept, c)
	}
	slices.SortStableFunc(d.Table, func(a, b TableIssue) int { return a.Row - b.Row })
	d.Plan, err = d.render(origin, append(kept, fresh...), failing)
	return d, err
}

type foundPage struct{ path, role string }

func (d *Draft) discover(ctx context.Context, origin string, sitemaps []string, o Options) ([]foundPage, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	p := &Plan{Policy: Policy{PublicOrigin: origin}, ByPath: map[string]Case{}}
	sc, err := p.newScanner(origin, "", o, cancel)
	if err != nil {
		return nil, err
	}
	defer sc.client.CloseIdleConnections()
	_, agent, rb := sc.robots(ctx)
	if rb.code >= 300 && rb.code < 400 {
		if u, err := url.Parse(rb.h.Get("Location")); err == nil && u.IsAbs() {
			if other, err := Origin(u.Scheme + "://" + u.Host); err == nil && other != origin {
				return nil, fmt.Errorf("%s redirects to %s, use that address as --production", origin, other)
			}
		}
	}
	if agent == nil {
		reason := rb.problem
		if reason == "" {
			reason = fmt.Sprintf("HTTP %d or not a text file", rb.code)
		}
		return nil, fmt.Errorf("cannot read robots.txt of the live site: %s", reason)
	}
	if !allowed(ctx, agent, &url.URL{Path: "/"}) {
		return nil, errors.New("robots.txt closes the live site to crawlers, allow SEOReleaseGuard there first")
	}
	// Each group is tried in turn until one of them lists pages.
	var groups [][]string
	if len(sitemaps) > 0 {
		for i, v := range sitemaps {
			if sitemaps[i] = wireURL(v); !validPath(sitemaps[i]) {
				return nil, fmt.Errorf("sitemap must be a path such as /sitemap.xml, got %q", v)
			}
		}
		groups = [][]string{sitemaps}
	} else {
		declared, foreign := declaredSitemaps(string(rb.data), origin)
		if len(declared) == 0 && foreign != "" {
			return nil, fmt.Errorf("robots.txt lists the sitemap on %s, use that address as --production or pass --sitemap", foreign)
		}
		if len(declared) > 0 {
			groups = append(groups, declared)
		}
		for _, guess := range []string{"/sitemap.xml", "/sitemap_index.xml", "/wp-sitemap.xml"} {
			if !slices.Contains(declared, guess) {
				groups = append(groups, []string{guess})
			}
		}
	}
	pages := []foundPage{{"/", "home"}}
	seen := map[string]bool{"/": true}
	sc.found = func(source, path string) {
		if !seen[path] && len(pages) < maxDiscovered {
			seen[path] = true
			pages = append(pages, foundPage{path, pageRole(source, path)})
		}
	}
	issue := ""
	for _, group := range groups {
		p.Policy.Sitemaps = group
		m := sc.maps(ctx, agent)
		if m.Entries > 0 {
			d.Sitemaps = group
			if m.Issue != "" {
				issue, _, _ = strings.Cut(m.Issue, " [evidence ")
				d.Skipped = append(d.Skipped, Finding{strings.Join(group, ", "), "sitemap read partly: " + issue})
			} else if !m.Complete {
				d.Skipped = append(d.Skipped, Finding{strings.Join(group, ", "), "sitemap read partly"})
			}
			return pages, nil
		}
		if issue == "" {
			issue, _, _ = strings.Cut(m.Issue, " [evidence ")
		}
	}
	if ctx.Err() != nil {
		return nil, errors.New("the sitemap did not load in time, raise --deadline")
	}
	if issue == "" {
		issue = "file unavailable"
	}
	return nil, fmt.Errorf("no pages found in the sitemap of %s (%s), pass its path with --sitemap", origin, issue)
}

// declaredSitemaps returns sitemap paths from robots.txt and the first origin
// of a sitemap hosted elsewhere.
func declaredSitemaps(body, origin string) (paths []string, foreign string) {
	for _, line := range strings.FieldsFunc(strings.TrimPrefix(body, "\ufeff"), func(r rune) bool { return r == '\n' || r == '\r' }) {
		line, _, _ = strings.Cut(line, "#")
		key, value, ok := strings.Cut(line, ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(key), "sitemap") {
			continue
		}
		value = strings.TrimSpace(value)
		if u, ok := sitemapURL(value, origin); ok {
			if path := u.RequestURI(); !slices.Contains(paths, path) && len(paths) < 64 {
				paths = append(paths, path)
			}
		} else if u, err := url.Parse(value); err == nil && u.Host != "" && foreign == "" {
			foreign = u.Scheme + "://" + u.Host
		}
	}
	return paths, foreign
}

var pageRoles = []string{"home", "category", "product", "page", "blog"}

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') })
}

func anyPrefix(list []string, prefixes ...string) bool {
	return slices.ContainsFunc(list, func(w string) bool {
		return slices.ContainsFunc(prefixes, func(p string) bool { return strings.HasPrefix(w, p) })
	})
}

// pageRole names the page type from the sitemap file first, since shop
// platforms split their maps by type, then from the parent folders.
func pageRole(source, path string) string {
	file := words(source)
	switch {
	case anyPrefix(file, "categor", "collection", "catalog") || slices.Contains(file, "cat"):
		return "category"
	case anyPrefix(file, "product", "goods"):
		return "product"
	case anyPrefix(file, "blog", "post", "article", "news"):
		return "blog"
	}
	path, _, _ = strings.Cut(path, "?")
	path = strings.TrimSuffix(path, "/")
	folders := words(path[:strings.LastIndex(path, "/")+1])
	switch {
	case anyPrefix(folders, "product", "goods"):
		return "product"
	case anyPrefix(folders, "categor", "collection"):
		return "category"
	case anyPrefix(folders, "blog", "post", "article", "news"):
		return "blog"
	}
	return "page"
}

var languageFolder = regexp.MustCompile(`^[a-z]{2}(-[a-z]{2})?$`)

// segments drops the query, the trailing slash and a leading language folder.
func segments(path string) []string {
	path, _, _ = strings.Cut(path, "?")
	parts := strings.FieldsFunc(path, func(r rune) bool { return r == '/' })
	if len(parts) > 0 && languageFolder.MatchString(parts[0]) {
		return parts[1:]
	}
	return parts
}

// nameSections finds what file and folder names cannot tell: the home page of
// each language, and sections, which are pages with other pages below them.
func nameSections(pages []foundPage) {
	parents := map[string]bool{}
	for _, page := range pages {
		path, _, _ := strings.Cut(page.path, "?")
		path = strings.TrimSuffix(path, "/")
		for i := strings.LastIndex(path, "/"); i > 0; i = strings.LastIndex(path, "/") {
			if path = path[:i]; parents[path] {
				break
			}
			parents[path] = true
		}
	}
	for i := range pages {
		page := &pages[i]
		parts := segments(page.path)
		switch {
		case len(parts) == 0 && !strings.Contains(page.path, "?"):
			page.role = "home"
		case page.role == "page" && parents[strings.TrimSuffix(page.path, "/")]:
			page.role = "category"
			if anyPrefix(words(parts[len(parts)-1]), "blog", "article", "news") {
				page.role = "blog"
			}
		}
	}
}

// spread takes whole levels from the root down while they fit, since main
// sections sit there, and then samples the first level that does not fit.
func spread(pages []foundPage, n int) []foundPage {
	levels := map[int][]foundPage{}
	deepest := 0
	for _, page := range pages {
		depth := len(segments(page.path))
		levels[depth] = append(levels[depth], page)
		deepest = max(deepest, depth)
	}
	var out []foundPage
	for depth := 0; depth <= deepest && len(out) < n; depth++ {
		level, left := levels[depth], n-len(out)
		if len(level) <= left {
			out = append(out, level...)
			continue
		}
		for i := range left {
			out = append(out, level[i*len(level)/left])
		}
	}
	return out
}

// selectPages shares the limit between page types. The same map always gives
// the same pages.
func selectPages(pages []foundPage, limit int) []foundPage {
	byRole := map[string][]foundPage{}
	for _, page := range pages {
		byRole[page.role] = append(byRole[page.role], page)
	}
	quota := map[string]int{}
	for left := min(limit, len(pages)); left > 0; {
		for _, role := range pageRoles {
			if left > 0 && quota[role] < len(byRole[role]) {
				quota[role]++
				left--
			}
		}
	}
	var out []foundPage
	for _, role := range pageRoles {
		out = append(out, spread(byRole[role], quota[role])...)
	}
	return out
}

// caseID keeps readable addresses and falls back to a digest for the rest.
func caseID(path string, used map[string]bool) string {
	id := "home"
	if path != "/" {
		id = strings.Trim(strings.Map(func(r rune) rune {
			if r < 0x80 && ident.MatchString(string(r)) || r == '-' || r == '_' || r == '.' {
				return r
			}
			return '-'
		}, path), "-_.")
	}
	if strings.Contains(path, "%") || !ident.MatchString(id) || used[id] {
		if strings.Contains(path, "%") || id == "" {
			id = "page"
		}
		id = id[:min(len(id), 80)] + "-" + digest([]byte(path))[:12]
	}
	used[id] = true
	return id
}

// render writes both files and loads them back through the public parser.
func (d *Draft) render(origin string, cases []Case, failing map[string]bool) (*Plan, error) {
	u, _ := url.Parse(origin)
	profile := strings.Trim(strings.Map(func(r rune) rune {
		if r == ':' || r == '[' || r == ']' {
			return '-'
		}
		return r
	}, u.Host), "-")
	var y strings.Builder
	fmt.Fprintf(&y, `# Contract for %[1]s, drafted by seo-guard init from the live site.
# Review it before the first check:
#   - add the pages that bring the most traffic if they are missing,
#   - remove pages that the new site drops on purpose.
# If addresses change, run init again with --redirects and the table of old and
# new addresses. To add one by hand, put the new page into catalog.csv with the
# role new. Then give the old one the role moved, status 301 and the ID of the
# new page in the redirect column.
# Update required_cases after every change in the catalog.
# mode: require       every page must pass.
# mode: no_regression the live site already fails somewhere. Old defects stay
#                     warnings and only new ones block the release.
version: 1
profile: %[2]s
public_origin: %[1]s
inventory: catalog.csv
required_cases: %[3]d
rules:
  - {id: HTTP, check: http}
`, origin, profile[:min(len(profile), 100)], len(cases))
	has := func(role string) bool {
		return slices.ContainsFunc(cases, func(c Case) bool { return c.Role == role })
	}
	// Redirects have no HTML. Named roles keep them out of the page rules.
	var roles []string
	for _, role := range pageRoles {
		if has(role) {
			roles = append(roles, role)
		}
	}
	for _, r := range [][3]string{{"CANONICAL", "canonical", "self"}, {"ROBOTS", "robots", "allow"}, {"INDEX", "indexing", "open"}} {
		own, mode := slices.Clone(roles), "require"
		if r[1] == "robots" && has("moved") {
			own = append(own, "moved") // Google must be able to open an address to follow its redirect.
		}
		line := func(id, mode string, roles []string) {
			if len(roles) > 0 {
				fmt.Fprintf(&y, "  - {id: %s, check: %s, expect: %s, mode: %s, roles: [%s]}\n", id, r[1], r[2], mode, strings.Join(roles, ", "))
			}
		}
		if !failing[r[0]] {
			if has("new") {
				own = append(own, "new")
			}
		} else if mode = "no_regression"; has("new") {
			// A new page has no past defects to tolerate.
			line("NEW-"+r[0], "require", []string{"new"})
		}
		line(r[0], mode, own)
	}
	var b bytes.Buffer
	w := csv.NewWriter(&b)
	_ = w.Write(strings.Split(CSVHeader, ","))
	for _, c := range cases {
		row := make([]string, strings.Count(CSVHeader, ",")+1)
		row[0], row[1], row[2], row[3], row[5] = c.ID, c.Role, c.Path, fmt.Sprint(c.Status), c.Redirect
		_ = w.Write(row)
	}
	w.Flush()
	d.YAML, d.CSV = []byte(y.String()), b.Bytes()
	return Parse(d.YAML, d.CSV)
}
