package guard

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// Brief explains a verdict to somebody who sees the report for the first
// time: what the decision rests on and what to do next.
type Brief struct {
	Lead, Text  string
	Next        string // Part of the report to open: fixes, after, coverage or run.
	Button      string
	Left        string // What is still open, for the line that stays on screen.
	Done, Total int    // Changes that the contract requires from this release.
	Planned     bool   // At least one of them is a move or a new page.
	New, Open   int    // Blockers that appeared, and required changes not done.
	Track       []bool // One mark per required change, if they fit in a row.
}

// String is the explanation alone, for a terminal and a pull request.
func (b Brief) String() string { return strings.TrimSpace(b.Lead + " " + b.Text) }

const maxTrack = 24

// planned says that the release had to change the answer of this address. The
// live site could not meet the rule, because the page moves or is new.
func (r Row) planned() bool {
	before := withoutEvidence(r.Before)
	return r.Check == "http" && r.Change != "no baseline" && r.Expected != "" && len(before) >= 3 && before[0] >= '1' && before[0] <= '5' && before != r.Expected
}

// Brief counts in one unit, required changes. A reader can then tell why a
// release without a single new problem still has to wait.
func (r Result) Brief(lang string) Brief {
	var b Brief
	fixes := 0
	for _, row := range r.Rows {
		required := row.Mode == "require" && row.Severity == "critical"
		planned := row.planned()
		switch {
		case row.Decision == "pass" && required && (row.Change == "fixed" || row.Change == "allowed" && planned):
			b.Done++
		case row.Decision == "block" && (row.Change == "existing" || planned):
			b.Open++
		case row.Decision == "block":
			b.New++
			planned = false
		default:
			planned = false
		}
		if planned {
			b.Planned = true
		} else if row.Change == "fixed" && required || row.Change == "existing" && row.Decision == "block" {
			fixes++
		}
	}
	b.Total = b.Done + b.Open
	say := func(text string, values ...any) string { return fmt.Sprintf(word(lang, text), values...) }
	done := "%d of %d required fixes are done."
	if b.Planned && fixes == 0 {
		done = "%d of %d planned changes are done."
	} else if b.Planned {
		done = "%d of %d required changes are done."
	}
	switch {
	case r.Code == 1:
		b.Next, b.Button, b.Left = "fixes", say("Show what to fix"), say("%d to fix", r.Blockers)
		switch {
		case b.New == 0 && b.Planned:
			b.Lead = say(done, b.Done, b.Total)
			b.Text = say("Nothing else broke, but the release still needs %s.", amount(lang, b.Open, "planned change"))
		case b.New == 0:
			b.Lead = say(done, b.Done, b.Total)
			b.Text = say("Nothing new broke, but the release still has to fix %s.", amount(lang, b.Open, "old problem"))
		default:
			b.Lead = amount(lang, b.New, "new problem")
			if b.Open > 0 {
				noun := "unfinished fix"
				if b.Planned {
					noun = "unfinished change"
				}
				b.Lead = say("%s and %s", b.Lead, amount(lang, b.Open, noun))
			}
			b.Lead += "."
			b.Text = say("The list below shows what to change on each page. Then run the check again.")
		}
		if r.Unknown > 0 {
			b.Text += " " + say("No answer for %s more.", amount(lang, r.Unknown, "check"))
		}
		if row, ok := r.onlyBlocker(); ok {
			name := shortName(row.URL)
			b.Button = say("Review %s", name)
			if b.New == 0 {
				b.Text = say("Nothing new broke, but one required change is still open.")
			} else {
				b.Text = ""
			}
			b.Text = strings.TrimSpace(b.Text + " " + name + ": " + startLower(r.Fixes(lang)[0].Title) + ".")
		}
	case r.Code == 0 && len(r.Notes) > 0:
		b.Next, b.Button, b.Left = "after", say("Show what to do after launch"), say("%d after launch", r.Deferred)
		b.Lead = say("Nothing on staging stops the launch.")
		b.Text = say("The live site has to confirm %s. Repeat the check right after the launch.", amount(lang, r.Deferred, "check"))
		if r.Deferred == 0 {
			b.Text, b.Left = say("Repeat the check right after the launch."), ""
		}
	case r.Code == 0:
		b.Next, b.Button, b.Left = "coverage", say("Show what was checked"), say("%d of %d pages", r.Received, r.Cases)
		b.Lead = say("All required checks passed.")
		if b.Total > 0 {
			b.Lead = say(done, b.Done, b.Total)
		}
		b.Text = say("The release can go ahead. This covers %s and %s of this run.", amount(lang, r.Received, "page"), amount(lang, len(r.Rows), "check"))
		if !r.Verified && (r.Build != "" || r.BaselineBuild != "") {
			b.Text = say("Diagnostic result only. Release approval requires two verified builds.")
		}
		if r.Warnings > 0 {
			b.Text += " " + say("Warnings that do not stop it: %d.", r.Warnings)
		}
	case r.Code == 2:
		b.Next, b.Button, b.Left = "fixes", say("Show what is missing"), say("%d without an answer", r.Unknown)
		b.Lead = say("No answer for %s.", amount(lang, r.Unknown, "required check"))
		b.Text = say("Nothing failed so far, but the release cannot be approved without them. Restore access and run the check again.")
		if groups := groupFixes(r.Fixes(lang)); len(groups) > 0 && len(groups[0].Fixes) == 1 {
			b.Text = groups[0].Fixes[0].Title + ". " + say("Restore access and run the check again. Until then the release is not approved.")
		}
		switch r.Reason {
		case "production or candidate build unverified":
			b.Lead = say("The site did not confirm its build.")
			b.Text = say("Both sites should return the expected build ID. Correct that and run the check again.")
		case "incomplete production scan":
			b.Lead = say("The live site was checked only in part.")
			b.Text = say("%d of %d pages answered. Restore access to the rest and run the check again.", r.BaselineReceived, r.Cases)
		}
		if r.Unknown == 0 {
			b.Next, b.Button, b.Left = "run", say("Run details"), ""
		}
	default:
		b.Next, b.Button = "run", say("Run details")
		if r.Reason != "" {
			b.Lead = startUpper(evidence(lang, r.Reason)) + "."
		}
		b.Text = say("There is no verdict about the site itself. Fix the cause and run the check again.")
		switch r.Reason {
		case "deployment header missing, mixed or different from expected build", "browser received a different build":
			b.Lead = say("The pages came from different builds.")
			b.Text = say("Finish the deployment or clear the cache, so that every page returns the same build ID. Then run the check again.")
		case "snapshot incompatible with plan":
			b.Lead = say("The saved snapshot belongs to another contract.")
			b.Text = say("Collect a new snapshot with the current contract and run the check again.")
		}
	}
	// Marks explain a result only when nothing else is in the way.
	if b.Total > 1 && b.Total <= maxTrack && b.New == 0 && r.Code <= 1 {
		b.Track = make([]bool, b.Total)
		for i := range b.Done {
			b.Track[i] = true
		}
	}
	return b
}

func (r Result) onlyBlocker() (found Row, ok bool) {
	for _, row := range r.Rows {
		if row.Decision == "block" {
			if ok {
				return Row{}, false
			}
			found, ok = row, true
		}
	}
	return found, ok
}

func startLower(s string) string {
	first := []rune(s)
	first[0] = unicode.ToLower(first[0])
	return string(first)
}

func startUpper(s string) string {
	first := []rune(s)
	first[0] = unicode.ToUpper(first[0])
	return string(first)
}

// shortName is how a team calls the page: its SKU, or its path.
func shortName(url string) string {
	path, query, _ := strings.Cut(url, "?")
	if _, value, ok := strings.Cut(query, "="); ok && value != "" && len(value) <= 24 && !strings.ContainsAny(value, "&=%") {
		return value
	}
	if runes := []rune(path); len(runes) > 32 {
		return "…" + string(runes[len(runes)-31:])
	}
	return path
}

// amount joins a number with the right form of a noun.
func amount(lang string, n int, noun string) string {
	if lang != "uk" {
		if n != 1 {
			if noun += "s"; strings.HasSuffix(noun, "fixs") {
				noun = strings.TrimSuffix(noun, "s") + "es"
			}
		}
		return fmt.Sprintf("%d %s", n, noun)
	}
	form := 2
	if tens := n % 100; tens < 11 || tens > 14 {
		if n%10 == 1 {
			form = 0
		} else if n%10 >= 2 && n%10 <= 4 {
			form = 1
		}
	}
	forms := strings.Split(word(lang, "N "+noun), "|")
	return fmt.Sprintf("%d %s", n, forms[min(form, len(forms)-1)])
}

// Metric is a number under the verdict. Each one names its unit, because the
// report counts pages, checks and changes at the same time.
type Metric struct {
	Class, Icon, Label, Note string
	Value, Of                int
	Tab                      string // Quick filter that shows the rows behind it.
}

// Zero marks a number that needs no attention.
func (m Metric) Zero() bool { return m.Value == 0 }

// Shown hides an empty counter on a phone unless the decision rests on it.
func (m Metric) Shown() bool { return !m.Zero() || m.Class != "grey" && m.Class != "gold" }

func (r Result) metrics(lang string, b Brief) []Metric {
	say := func(text string, values ...any) string { return fmt.Sprintf(word(lang, text), values...) }
	tab := func(n int, name string) string {
		if n == 0 {
			return ""
		}
		return name
	}
	blockers := say("none")
	switch {
	case b.New > 0 && b.Open > 0:
		blockers = say("%d new, %d not finished", b.New, b.Open)
	case b.New > 0:
		blockers = say("all new")
	case b.Open > 0:
		blockers = say("0 new, all known before")
		if b.Planned {
			blockers = say("0 new, all planned")
		}
	}
	fixed := Metric{"green", "double", say("Fixed"), say("since the old site"), r.Fixed, 0, tab(r.Fixed, "fixed")}
	if b.Total > 0 {
		fixed.Label, fixed.Value, fixed.Of, fixed.Note = say("Required fixes"), b.Done, b.Total, say("%d left", b.Open)
		if b.Planned {
			fixed.Label = say("Planned changes")
		}
		if b.Open == 0 {
			fixed.Note = say("all done")
		}
	}
	unknown, warnings := say("every check answered"), say("none")
	if r.Unknown > 0 {
		unknown = say("no approval without them")
	}
	if r.Warnings > 0 {
		warnings = say("do not stop the release")
	}
	return []Metric{
		{"total", "globe", say("Pages checked"), amount(lang, len(r.Rows), "check"), r.Received, r.Cases, ""},
		{"red", "stop", say("Blockers"), blockers, r.Blockers, 0, tab(r.Blockers, "block")},
		fixed,
		{"grey", "question", say("Unverified"), unknown, r.Unknown, 0, tab(r.Unknown, "unknown")},
		{"gold", "warning", say("Warnings & waivers"), warnings, r.Warnings, 0, ""},
	}
}

// Coverage is one rule with the pages behind it. A pass means exactly this.
type Coverage struct {
	Rule, Check          string
	Total, Passed, Later int
}

func (r Result) coverage(lang string) []Coverage {
	var out []Coverage
	for _, row := range r.Rows {
		i := slices.IndexFunc(out, func(c Coverage) bool { return c.Rule == row.Rule })
		if i < 0 {
			name := checkNames[row.Check]
			if name == "" {
				name = row.Check
			}
			i, out = len(out), append(out, Coverage{Rule: row.Rule, Check: word(lang, name)})
		}
		out[i].Total++
		switch row.Decision {
		case "pass":
			out[i].Passed++
		case "deferred":
			out[i].Later++
		}
	}
	return out
}

var checkNames = map[string]string{
	"http": "HTTP status", "canonical": "Canonical", "robots": "Robots.txt", "indexing": "Indexability",
	"sitemap": "XML sitemap", "links": "Internal links", "hreflang": "Hreflang", "product": "Product schema",
	"marker": "Page identity", "variant_ui": "Variant selection",
}
