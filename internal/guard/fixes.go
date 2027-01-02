package guard

import (
	"fmt"
	"strings"
	"time"
)

// Fix is one cause and every address where it shows up, written for the
// person who changes the site.
type Fix struct {
	Level         string // block, unknown or warning
	Title, Advice string
	Items         []FixItem
}

// FixItem compares one address with the contract.
type FixItem struct{ URL, Now, Want string }

const maxShown = 5

// Shown and Rest split a long list for the report.
func (f Fix) Shown() []FixItem { return f.Items[:min(len(f.Items), maxShown)] }
func (f Fix) Rest() []FixItem  { return f.Items[min(len(f.Items), maxShown):] }

// causes lists what a page can get wrong in the order worth fixing, with the
// advice for each. Words come from the dictionary of the report.
var causes = []struct{ id, title, advice string }{
	{"server", "The server returns an error", "Fix the error on the server and repeat the check."},
	{"missing", "The page is missing from the new site", "Restore the page, or agree on a redirect from its old address."},
	{"new", "The new page does not open", "Open this page, or change its address in the redirect table."},
	{"no-redirect", "The old address has no redirect", "Add a redirect from each old address straight to the new one."},
	{"target", "The redirect leads to the wrong address", "Change the target. One redirect should lead straight to the right page."},
	{"code", "The redirect has another code", "Use the agreed code. A permanent move needs 301 or 308, and 302 is temporary."},
	{"redirects", "A redirect opens instead of the page", "The page should open at this address. If the address changed on purpose, add it to the redirect table."},
	{"still-open", "A removed page still opens", "Return the agreed code for this address."},
	{"response", "The server response is different", "Compare the response with the expected one."},
	{"noindex", "The page is closed to Google", "Remove noindex from the page code or from the X-Robots-Tag header."},
	{"index", "The page should stay out of Google", "Add noindex to the page."},
	{"robots", "robots.txt blocks the page", "Remove the Disallow rule that covers this address."},
	{"robots-open", "robots.txt should block the page", "Add a Disallow rule for this address."},
	{"no-canonical", "The page has no canonical", "Add one canonical with the full address to the page code."},
	{"canonicals", "The page has several canonical tags", "Leave one canonical tag in the page code."},
	{"site", "Canonical leads to another site", "Use the public address of the site, not the address of staging."},
	{"form", "Canonical is written incorrectly", "Write the full address of the page with https."},
	{"canonical", "Canonical names the wrong page", "Google may drop these pages from search. Put the expected address into canonical."},
	{"copy", "Canonical should name the main page", "These pages are copies. Put the address of the main page into canonical."},
	{"link", "The Link header contradicts canonical", "Name the same address in the header and in the page code, or remove the header."},
	{"no-sitemap", "The page is missing from the sitemap", "Add the address to the sitemap."},
	{"sitemap", "The sitemap has extra addresses or errors", "Leave only working main addresses in the sitemap."},
	{"links", "Links lead to addresses with a SKU", "Link to the main address of the product."},
	{"hreflang", "Language versions are not connected", "Each language version should link to all the others and get a link back."},
	{"product", "Product markup describes another product", "Check the product ID and SKU in the JSON-LD code."},
	{"variant_ui", "The page shows another product variant", "The selected variant, price and currency should match the catalog."},
	{"marker", "Another page opens instead", "Check for a login form or a fallback template."},
	{"baseline", "The old site gave no data to compare", "Repeat the check when the old site answers."},
	{"unread", "The check could not read the page", "Open the site for the check, without a password or limits, and repeat it."},
}

// cause sorts a row by what has to change, not by the rule that noticed it.
func (r Row) cause() string {
	if r.State == "pass" {
		return "baseline"
	}
	if r.State != "fail" {
		return "unread"
	}
	switch r.Check {
	case "http":
		want, target, moved := strings.Cut(r.Expected, " → ")
		got, to, redirected := strings.Cut(withoutEvidence(r.Actual), " → ")
		switch {
		case strings.HasPrefix(got, "5"):
			return "server"
		case moved && redirected && to != target:
			return "target"
		case moved && redirected:
			return "code"
		case moved:
			return "no-redirect"
		case r.Role == "new":
			return "new"
		case want == "200" && redirected:
			return "redirects"
		case want == "200" && (got == "404" || got == "410"):
			return "missing"
		case want != "200" && got == "200":
			return "still-open"
		}
		return "response"
	case "indexing":
		if r.Expected == "noindex" {
			return "index"
		}
		return "noindex"
	case "robots":
		if r.Expected == "deny" {
			return "robots-open"
		}
		return "robots"
	case "canonical":
		switch {
		case r.Actual == "missing HTML canonical":
			return "no-canonical"
		case strings.Contains(r.Actual, " HTML tags (first "):
			return "canonicals"
		case strings.HasPrefix(r.Actual, "HTTP Link conflicts"):
			return "link"
		case strings.HasPrefix(r.Actual, "[wrong origin"):
			return "site"
		case strings.HasPrefix(r.Actual, "[relative URL"), strings.HasPrefix(r.Actual, "[invalid"):
			return "form"
		case withoutEvidence(r.Actual) == r.URL:
			return "copy"
		}
		return "canonical"
	case "sitemap":
		if r.Expected == "present" {
			return "no-sitemap"
		}
	}
	return r.Check
}

// sides returns what the page does now and what it should do. One side stays
// empty when the title of the cause already says it.
func (r Row) sides(lang, cause string) (now, want string) {
	now = plain(lang, r.Actual)
	switch cause {
	case "baseline":
		return plain(lang, r.Before), ""
	case "unread", "noindex", "sitemap", "links", "hreflang", "product", "variant_ui", "marker":
		return now, ""
	case "index", "robots", "robots-open", "no-sitemap":
		return "", ""
	case "no-canonical":
		now = ""
	}
	if r.Check == "http" {
		return "HTTP " + now, "HTTP " + plain(lang, r.Expected)
	}
	_, want, _ = strings.Cut(r.Expected, "→ ")
	return now, want
}

// Headline is the verdict in words. The bar marks the part to stress.
func (r Result) Headline() string {
	switch {
	case r.Code == 0 && len(r.Notes) > 0:
		return "Staging|passed"
	case r.Code == 0:
		return "Release|passed"
	case r.Code == 1:
		return "Release|blocked"
	case r.Code == 2:
		return "Evidence|incomplete"
	}
	return "Check|failed"
}

// Fixes groups everything that needs attention by cause. Accepted exceptions
// and checks that wait for the live site stay out.
func (r Result) Fixes(lang string) []Fix {
	var out []Fix
	for _, level := range []string{"block", "unknown", "warning"} {
		found := map[string][]FixItem{}
		for _, row := range r.Rows {
			if row.Decision == level {
				id := row.cause()
				now, want := row.sides(lang, id)
				found[id] = append(found[id], FixItem{row.URL, now, want})
			}
		}
		for _, v := range causes {
			items := found[v.id]
			if len(items) == 0 {
				continue
			}
			advice := word(lang, v.advice)
			if dir := sharedFolder(items); dir != "" {
				advice += " " + fmt.Sprintf(word(lang, "All of them are in %s, so one change in the template may be enough."), dir)
			}
			out = append(out, Fix{level, word(lang, v.title), advice, items})
		}
	}
	return out
}

// sharedFolder finds the section that holds every address of a longer list.
func sharedFolder(items []FixItem) string {
	dir := ""
	for _, item := range items {
		parts := strings.SplitN(item.URL, "/", 3)
		if len(parts) < 3 || parts[1] == "" || dir != "" && dir != "/"+parts[1]+"/" {
			return ""
		}
		dir = "/" + parts[1] + "/"
	}
	if len(items) < 3 {
		return ""
	}
	return dir
}

// FixList is the same list as plain text for an email, a chat or a task.
func (r Result) FixList(lang string) string {
	fixes := r.Fixes(lang)
	if len(fixes) == 0 {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "SEO Release Guard · %s\n%s\n", r.Profile, strings.ReplaceAll(word(lang, r.Headline()), "|", " "))
	if t, err := time.Parse(time.RFC3339, r.Time); err == nil {
		layout := "2 Jan 2006, 15:04 UTC"
		if lang == "uk" {
			layout = "02.01.2006, 15:04 UTC"
		}
		fmt.Fprintln(&b, t.Format(layout))
	}
	level := ""
	for i, fix := range fixes {
		if fix.Level != level {
			level = fix.Level
			fmt.Fprintf(&b, "\n%s\n", strings.ToUpper(word(lang, levels[level])))
		}
		fmt.Fprintf(&b, "\n%d. %s (%d)\n%s\n", i+1, fix.Title, len(fix.Items), fix.Advice)
		for _, item := range fix.Items {
			fmt.Fprintf(&b, "  %s\n", item.URL)
			if item.Now != "" {
				fmt.Fprintf(&b, "    %s: %s\n", word(lang, "now"), item.Now)
			}
			if item.Want != "" {
				fmt.Fprintf(&b, "    %s: %s\n", word(lang, "should be"), item.Want)
			}
		}
	}
	return b.String()
}

var levels = map[string]string{"block": "Fix first", "unknown": "Check again", "warning": "Does not stop the launch"}
