package guard

import (
	"bytes"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Move is a usable row of a redirect table. Old and New are paths.
type Move struct {
	Row      int
	Old, New string // The same path twice means that the page stays.
	Status   int    // Redirect code, or 404 and 410 for a removed page.
}

// TableIssue is a row that somebody has to correct in the table itself.
type TableIssue struct {
	Row               int
	Old, New, Problem string
}

// Moves is a redirect table after review.
type Moves struct {
	Rows    []Move
	Issues  []TableIssue
	NewSite string // Address of the new site when the table names another one.
}

var redirectCodes = []int{301, 302, 303, 307, 308}

// siteOf compares hosts the way people write them, without www.
func siteOf(u *url.URL) string { return strings.TrimPrefix(strings.ToLower(u.Host), "www.") }

// tableAddress accepts a path, a full address and an address without https.
func tableAddress(cell, host string) (*url.URL, bool) {
	cell = strings.TrimSpace(cell)
	lower := strings.ToLower(cell)
	switch {
	case strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://"):
	case strings.HasPrefix(cell, "/") && !strings.HasPrefix(cell, "//"):
	case strings.TrimPrefix(lower, "www.") == host || strings.HasPrefix(strings.TrimPrefix(lower, "www."), host+"/"):
		cell = "https://" + cell
	default:
		return nil, false
	}
	u, err := url.Parse(wireURL(cell))
	if err != nil || u.IsAbs() && u.Host == "" {
		return nil, false
	}
	return u, true
}

type tableLine struct {
	row   int
	cells []string
}

func (l tableLine) cell(i int) string {
	if i < 0 || i >= len(l.cells) {
		return ""
	}
	return strings.TrimSpace(l.cells[i])
}

// tableLines finds the delimiter that separates two addresses in a row. It
// returns all lines, the index of that first row and both address columns.
func tableLines(raw []byte, host string) (lines []tableLine, start, oldCol, newCol int, err error) {
	switch {
	case bytes.HasPrefix(raw, []byte("PK\x03\x04")):
		return nil, 0, 0, 0, errors.New("the redirect table is an Excel workbook, save it as CSV UTF-8 first")
	case bytes.HasPrefix(raw, []byte{0xff, 0xfe}) || bytes.HasPrefix(raw, []byte{0xfe, 0xff}) || !utf8.Valid(raw):
		return nil, 0, 0, 0, errors.New("the redirect table must be saved as CSV UTF-8")
	}
	raw = bytes.TrimPrefix(raw, []byte("\ufeff"))
	for _, delimiter := range []rune{'\t', ';', ','} {
		r := csv.NewReader(bytes.NewReader(raw))
		r.Comma, r.FieldsPerRecord, r.LazyQuotes, r.TrimLeadingSpace = delimiter, -1, true, delimiter != '\t'
		lines, start = nil, -1
		for {
			cells, e := r.Read()
			if e == io.EOF {
				break
			}
			if e != nil {
				return nil, 0, 0, 0, fmt.Errorf("redirect table: %w", e)
			}
			row, _ := r.FieldPos(0)
			lines = append(lines, tableLine{row, cells})
			if start >= 0 {
				continue
			}
			var found []int
			for i, cell := range cells {
				if _, ok := tableAddress(cell, host); ok {
					found = append(found, i)
				}
			}
			if len(found) > 1 {
				start, oldCol, newCol = len(lines)-1, found[0], found[1]
			}
		}
		if start >= 0 {
			return lines, start, oldCol, newCol, nil
		}
	}
	return nil, 0, 0, 0, errors.New("the redirect table has no row with two addresses, put the old address in one column and the new one in the next")
}

// statusColumn is the first column after both addresses that holds nothing
// but response codes. Row numbers stand before the addresses.
func statusColumn(lines []tableLine, after int) int {
	width := 0
	for _, l := range lines {
		width = max(width, len(l.cells))
	}
	for i := after + 1; i < width; i++ {
		codes := 0
		for _, l := range lines {
			text := l.cell(i)
			if text == "" {
				continue
			}
			code, err := strconv.Atoi(text)
			if err != nil || code != 200 && code != 404 && code != 410 && !slices.Contains(redirectCodes, code) {
				codes = 0
				break
			}
			codes++
		}
		if codes > 0 {
			return i
		}
	}
	return -1
}

// ReadMoves reads a table in the shape people already have: CSV with commas,
// semicolons or tabs, with or without a header and with extra columns. The
// first two columns with addresses are the old and the new one.
func ReadMoves(raw []byte, origin string, status int) (Moves, error) {
	var out Moves
	if !slices.Contains(redirectCodes, status) {
		return out, errors.New("redirect status must be 301, 302, 303, 307 or 308")
	}
	origin, err := Origin(origin)
	if err != nil {
		return out, err
	}
	site, _ := url.Parse(origin)
	host := siteOf(site)
	lines, start, oldCol, newCol, err := tableLines(raw, host)
	if err != nil {
		return out, err
	}
	statusCol := statusColumn(lines[start:], max(oldCol, newCol))
	if start > 0 {
		header := lines[start-1]
		if anyPrefix(nameWords(header.cell(oldCol)), "new", "target", "destination", "to", "нов") &&
			anyPrefix(nameWords(header.cell(newCol)), "old", "source", "from", "current", "стар") {
			oldCol, newCol = newCol, oldCol
		}
	}
	// The new site is the one that most rows lead to. A tie means no move.
	hosts, address := map[string]int{}, map[string]string{}
	for _, l := range lines[start:] {
		if u, ok := tableAddress(l.cell(newCol), host); ok {
			h := host
			if u.Host != "" {
				h = siteOf(u)
				address[h] = u.Scheme + "://" + strings.ToLower(u.Host)
			}
			hosts[h]++
		}
	}
	target := host
	for _, h := range slices.Sorted(maps.Keys(hosts)) {
		if hosts[h] > hosts[target] {
			target = h
		}
	}
	if target != host {
		out.NewSite = address[target]
	}
	parse := func(text, want string) (string, string) {
		if strings.ContainsAny(text, "*^$") || strings.Contains(text, "(.") {
			return "", "a pattern, list the addresses one by one"
		}
		u, ok := tableAddress(text, host)
		switch {
		case !ok:
			return "", "not an address"
		case u.Host != "" && siteOf(u) != want:
			return "", "an address of another site"
		case u.Fragment != "" || strings.Contains(text, "#"):
			return "", "a part of a page after #, redirects lead to whole pages"
		}
		if u.Path == "" {
			u.Path = "/"
		}
		if path := wireURL(u.RequestURI()); validPath(path) {
			return path, ""
		}
		return "", "not an address"
	}
	var rows []Move
	for _, l := range lines[start:] {
		from, to := l.cell(oldCol), l.cell(newCol)
		if from == "" && to == "" {
			continue
		}
		report := func(problem string) {
			out.Issues = append(out.Issues, TableIssue{l.row, from, to, problem})
		}
		m := Move{Row: l.row, Status: status}
		if code, err := strconv.Atoi(l.cell(statusCol)); err == nil && (slices.Contains(redirectCodes, code) || code == 404 || code == 410) {
			m.Status = code
		}
		var problem string
		if m.Old, problem = parse(from, host); problem != "" {
			report("old address: " + problem)
			continue
		}
		if to == "" {
			if m.Status != 404 && m.Status != 410 {
				report("no new address")
				continue
			}
			rows = append(rows, m)
			continue
		}
		if m.New, problem = parse(to, target); problem != "" {
			report("new address: " + problem)
			continue
		}
		if m.Status == 404 || m.Status == 410 {
			m.Status = status
		}
		rows = append(rows, m)
	}
	out.review(rows)
	return out, nil
}

// nameWords splits a header without dropping Cyrillic letters.
func nameWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return strings.ContainsRune(" \t_-/:.()", r) })
}

// review finds rows that contradict each other. The contract always expects
// one redirect straight to the last page, because that is what should ship.
func (t *Moves) review(rows []Move) {
	report := func(m Move, format string, args ...any) {
		t.Issues = append(t.Issues, TableIssue{m.Row, m.Old, m.New, fmt.Sprintf(format, args...)})
	}
	byOld := map[string]Move{}
	var unique []Move
	for _, m := range rows {
		if first, ok := byOld[m.Old]; ok {
			if first.New != m.New {
				report(m, "row %d already sends this address to %s", first.Row, first.New)
			}
			continue
		}
		byOld[m.Old] = m
		unique = append(unique, m)
	}
	home := 0
	for _, m := range unique {
		if m.New == "" || m.New == m.Old {
			t.Rows = append(t.Rows, m)
			continue
		}
		next, seen := m.New, map[string]bool{m.Old: true}
		hop, more := byOld[next]
		for more && hop.New != next && hop.New != "" && !seen[next] {
			seen[next] = true
			next = hop.New
			hop, more = byOld[next]
		}
		switch {
		case seen[next]:
			report(m, "redirect loop")
			continue
		case more && hop.New == "":
			report(m, "leads to a removed page")
			continue
		case next != m.New:
			report(m, "redirect chain, point this row at %s", next)
			m.New = next
		}
		if m.New == "/" {
			home++
		}
		t.Rows = append(t.Rows, m)
	}
	if home > 1 {
		t.Issues = append(t.Issues, TableIssue{0, "", "/", fmt.Sprintf("%d addresses lead to the home page, Google may treat them as missing pages", home)})
	}
	slices.SortStableFunc(t.Issues, func(a, b TableIssue) int { return a.Row - b.Row })
}

// uncovered lists sitemap pages that the table seems to have forgotten: most
// of their folder moves, but they have no row of their own.
func (t Moves) uncovered(pages []foundPage) []foundPage {
	folder := func(path string) string {
		path, _, _ = strings.Cut(path, "?")
		path = strings.TrimSuffix(path, "/")
		return path[:strings.LastIndex(path, "/")+1]
	}
	listed, moving, total := map[string]bool{}, map[string]int{}, map[string]int{}
	for _, m := range t.Rows {
		listed[m.Old], listed[m.New] = true, true
		// A page renamed inside its folder does not take the folder along.
		if m.New != "" && folder(m.New) != folder(m.Old) {
			moving[folder(m.Old)]++
		}
	}
	for _, page := range pages {
		total[folder(page.path)]++
	}
	most := func(dir string) bool { return dir != "/" && moving[dir] > 1 && moving[dir]*2 >= total[dir] }
	var out []foundPage
	for _, page := range pages {
		if !listed[page.path] && (most(folder(page.path)) || most(strings.TrimSuffix(page.path, "/")+"/")) {
			out = append(out, page)
		}
	}
	return out
}

// Review returns every remark on the redirect table as CSV for its author.
func (d *Draft) Review(lang string) []byte {
	var b bytes.Buffer
	b.WriteString("\ufeff")
	w := csv.NewWriter(&b)
	w.UseCRLF = true
	header := []string{"row", "old", "new", "problem"}
	if lang == "uk" {
		w.Comma = ';' // Excel with Ukrainian settings splits columns by it.
		header = []string{"Рядок", "Стара адреса", "Нова адреса", "Що виправити"}
	}
	_ = w.Write(header)
	// The cells come from a website and a stranger's file. Keep a
	// spreadsheet from running them as formulas.
	safe := func(s string) string {
		if strings.IndexAny(s, "=+-@\t\r") == 0 {
			return "'" + s
		}
		return s
	}
	for _, v := range d.Table {
		row := ""
		if v.Row > 0 {
			row = strconv.Itoa(v.Row)
		}
		_ = w.Write([]string{row, safe(v.Old), safe(v.New), evidence(lang, v.Problem)})
	}
	for _, v := range d.Forgotten {
		_ = w.Write([]string{"", safe(v.Path), "", evidence(lang, v.Reason)})
	}
	w.Flush()
	return b.Bytes()
}
