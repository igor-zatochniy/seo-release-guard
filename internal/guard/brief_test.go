package guard

import (
	"fmt"
	"strings"
	"testing"
)

func TestBriefExplainsTheDecision(t *testing.T) {
	canonical := func(sku, change, decision string) Row {
		row := Row{URL: "/uk/tea/?sku=" + sku, Rule: "SKU-CAN-01", Check: "canonical", Mode: "require", Severity: "critical", Before: "/uk/tea/?sku=" + sku, Actual: "/uk/tea/?sku=" + sku, Expected: "1 HTML → https://shop.example/uk/tea/", State: "fail", Change: change, Decision: decision}
		if decision == "pass" {
			row.Actual, row.State = "/uk/tea/", "pass"
		}
		return row
	}
	http := func(url, before, actual, want, change, decision string) Row {
		state := "fail"
		if decision == "pass" {
			state = "pass"
		}
		return Row{URL: url, Rule: "HTTP", Check: "http", Mode: "require", Severity: "critical", Before: before, Actual: actual, Expected: want, State: state, Change: change, Decision: decision}
	}
	var fixed []Row
	for i := range 7 {
		fixed = append(fixed, canonical(fmt.Sprintf("M%d", i), "fixed", "pass"))
	}
	moved := http("/old/", "200", "301 → /new/", "301 → /new/", "allowed", "pass")
	opened := http("/new/", "404", "200", "200", "allowed", "pass")
	for _, tc := range []struct {
		name                   string
		r                      Result
		lead, text, next, left string
		done, total, fresh     int
		track                  string
		uk                     string
	}{
		{"one of eight left", Result{Code: 1, Blockers: 1, Rows: append([]Row{canonical("S100", "existing", "block")}, fixed...)},
			"7 of 8 required fixes are done.", "Nothing new broke, but one required change is still open. S100: canonical should name the main page.", "fixes", "1 to fix", 7, 8, 0, "+++++++-",
			"Виконано 7 з 8 обов’язкових правок."},
		{"two old problems", Result{Code: 1, Blockers: 2, Rows: append([]Row{canonical("S100", "existing", "block"), canonical("S50", "existing", "block")}, fixed...)},
			"7 of 9 required fixes are done.", "Nothing new broke, but the release still has to fix 2 old problems.", "fixes", "2 to fix", 7, 9, 0, "+++++++--", "Виконано 7 з 9 обов’язкових правок."},
		{"one new problem", Result{Code: 1, Blockers: 1, Rows: []Row{canonical("S100", "regression", "block")}},
			"1 new problem.", "S100: canonical should name the main page.", "fixes", "1 to fix", 0, 0, 1, "", "1 нова помилка."},
		{"migration", Result{Code: 1, Blockers: 3, Unknown: 2, Rows: []Row{moved, opened, http("/lost/", "200", "404", "200", "regression", "block"), http("/gone/", "200", "404", "200", "regression", "block"), http("/old2/", "200", "404", "301 → /new2/", "regression", "block")}},
			"2 new problems and 1 unfinished change.", "The list below shows what to change on each page. Then run the check again. No answer for 2 checks more.", "fixes", "3 to fix", 2, 3, 2, "", "2 нові помилки і 1 незавершена зміна."},
		{"planned change left", Result{Code: 1, Blockers: 1, Rows: []Row{moved, opened, http("/old2/", "200", "200", "301 → /new2/", "existing", "block")}},
			"2 of 3 planned changes are done.", "Nothing new broke, but one required change is still open. /old2/: the old address has no redirect.", "fixes", "1 to fix", 2, 3, 0, "++-", "Виконано 2 з 3 запланованих змін."},
		{"passed", Result{Code: 0, Cases: 8, Received: 8, Verified: true, Warnings: 2, Rows: fixed},
			"7 of 7 required fixes are done.", "The release can go ahead. This covers 8 pages and 7 checks of this run. Warnings that do not stop it: 2.", "coverage", "8 of 8 pages", 7, 7, 0, "+++++++", "Виконано 7 з 7 обов’язкових правок."},
		{"replay", Result{Code: 0, Build: "b", Rows: []Row{http("/", "200", "200", "200", "stable", "pass")}},
			"All required checks passed.", "Diagnostic result only. Release approval requires two verified builds.", "coverage", "0 of 0 pages", 0, 0, 0, "", "Усі обов’язкові перевірки пройдено."},
		{"closed staging", Result{Code: 0, Deferred: 56, Notes: []string{"robots.txt closes the whole staging site."}},
			"Nothing on staging stops the launch.", "The live site has to confirm 56 checks. Repeat the check right after the launch.", "after", "56 after launch", 0, 0, 0, "", "На тестовому сайті нічого не зупиняє запуск."},
		{"nothing deferred", Result{Code: 0, Notes: []string{"Every staging page has noindex."}},
			"Nothing on staging stops the launch.", "Repeat the check right after the launch.", "after", "", 0, 0, 0, "", "На тестовому сайті нічого не зупиняє запуск."},
		{"sitemap closed", Result{Code: 2, Unknown: 21, Reason: "missing mandatory evidence", Rows: []Row{{URL: "/", Rule: "MAP", Check: "sitemap", State: "pass", Decision: "unknown", Evidence: "Candidate sitemap scan incomplete"}}},
			"No answer for 21 required checks.", "The sitemap did not open completely. Restore access and run the check again. Until then the release is not approved.", "fixes", "21 without an answer", 0, 0, 0, "", "Без відповіді: 21 обов’язкова перевірка."},
		{"no build", Result{Code: 2, Reason: "production or candidate build unverified"},
			"The site did not confirm its build.", "Both sites should return the expected build ID. Correct that and run the check again.", "run", "", 0, 0, 0, "", "Сайт не підтвердив свою версію."},
		{"two builds", Result{Code: 3, Reason: "deployment header missing, mixed or different from expected build"},
			"The pages came from different builds.", "Finish the deployment or clear the cache, so that every page returns the same build ID. Then run the check again.", "run", "", 0, 0, 0, "", "Сторінки належать до різних версій сайту."},
		{"network", Result{Code: 3, Reason: "network error or timeout"},
			"Network error or timeout.", "There is no verdict about the site itself. Fix the cause and run the check again.", "run", "", 0, 0, 0, "", "Сайт не відповів."},
	} {
		b := tc.r.Brief("en")
		track := ""
		for _, done := range b.Track {
			track += map[bool]string{true: "+", false: "-"}[done]
		}
		if b.Lead != tc.lead || b.Text != tc.text || b.Next != tc.next || b.Left != tc.left || b.Button == "" {
			t.Errorf("%s: %+v", tc.name, b)
		}
		if b.Done != tc.done || b.Total != tc.total || b.New != tc.fresh || track != tc.track {
			t.Errorf("%s counts: %+v %q", tc.name, b, track)
		}
		uk := tc.r.Brief("uk")
		if uk.Lead != tc.uk {
			t.Errorf("%s in Ukrainian: %q", tc.name, uk.Lead)
		}
		for _, text := range []string{uk.Text, uk.Button} {
			if !cyrillic.MatchString(text) || strings.Contains(text, "|") || strings.Contains(text, "%!") {
				t.Errorf("%s in Ukrainian: %q", tc.name, text)
			}
		}
		for _, lang := range Languages {
			if err := tc.r.Write(t.TempDir(), lang); err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
		}
	}
}

func TestShortName(t *testing.T) {
	for url, want := range map[string]string{
		"/uk/tea/sencha/?sku=S100": "S100", "/blog/firing/": "/blog/firing/", "/?a=1&b=2": "/", "/": "/",
		"/" + strings.Repeat("long-section/", 5): "…ection/long-section/long-section/",
	} {
		if got := shortName(url); got != want && len([]rune(got)) != 32 {
			t.Errorf("%s: %q", url, got)
		}
	}
}

func TestTaskForDeveloper(t *testing.T) {
	r := Result{Code: 1, Blockers: 1, Profile: "shop", Build: "demo-partial", Rows: []Row{
		{URL: "/uk/tea/?sku=S100", Rule: "SKU-CAN-01", Check: "canonical", Before: "/uk/tea/?sku=S100", Actual: "/uk/tea/?sku=S100", Expected: "1 HTML → https://shop.example/uk/tea/", State: "fail", Change: "existing", Decision: "block"},
	}}
	task := r.tasks("en", r.Fixes("en"))[0]
	want := `Canonical should name the main page
shop · build demo-partial

The page is a copy. Put the address of the main page into canonical.

/uk/tea/?sku=S100
  now: /uk/tea/?sku=S100
  should be: https://shop.example/uk/tea/

How to check: Open the page source and find link rel="canonical". Then repeat the SEO Release Guard check. Rule to pass: SKU-CAN-01.`
	if got := task.Head + task.Items[0].Text + task.Tail; got != want {
		t.Errorf("task:\n%s", got)
	}
	// Two rules with the same request make one line, and both are named.
	double := r.Rows[0]
	double.Rule = "SKU-CAN-02"
	r.Rows = append(r.Rows, double)
	if fix := r.Fixes("en")[0]; len(fix.Items) != 1 || strings.Join(fix.Rules, " ") != "SKU-CAN-01 SKU-CAN-02" || !fix.Known() {
		t.Errorf("%+v", fix)
	}
}
