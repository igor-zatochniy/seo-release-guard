package guard

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var cyrillic = regexp.MustCompile(`\p{Cyrillic}`)

func read(t *testing.T, files ...string) string {
	t.Helper()
	var b strings.Builder
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(raw)
	}
	return b.String()
}

// Every phrase on the page needs a translation, including the ones added later.
func TestReportIsTranslated(t *testing.T) {
	page := read(t, "report.html")
	script := read(t, "report/interactions.js")
	texts := map[string]bool{"PASSED": true, "BLOCKED": true, "INCONCLUSIVE": true, "ERROR": true}
	collect := func(pattern, from string) {
		found := regexp.MustCompile(pattern).FindAllStringSubmatch(from, -1)
		if len(found) == 0 {
			t.Fatalf("nothing matches %s", pattern)
		}
		for _, m := range found {
			texts[m[1]] = true
		}
	}
	collect(`\{\{t "([^"]+)"`, page)
	collect(`\bt\('([^']+)'\)`, script)
	code := read(t, "brief.go", "fixes.go", "report.go")
	collect(`\bsay\("([^"]+)"`, code)
	collect(`\bword\(lang, "([^"]+)"`, code)
	for _, m := range regexp.MustCompile(`amount\(lang, [^"]+, "([^"]+)"\)|noun :?= "([^"]+)"|done :?= "([^"]+)"`).FindAllStringSubmatch(code, -1) {
		if m[3] != "" {
			texts[m[3]] = true
		} else {
			texts["N "+m[1]+m[2]] = true
		}
	}
	collect(`\['([^']+)','[a-z]+'\]`, script)
	_, block, _ := strings.Cut(script, "const hints = {")
	block, _, _ = strings.Cut(block, "\n};")
	collect(`\w+:'([^']+)'`, block)
	for _, v := range checkNames {
		texts[v] = true
	}
	for _, v := range verify {
		texts[v] = true
	}
	for _, v := range causes {
		texts[v.title], texts[v.advice] = true, true
	}
	for _, v := range levels {
		texts[v] = true
	}
	for _, v := range references {
		texts[v.to] = true
	}
	for _, key := range []string{"Release|passed", "Staging|passed", "Release|blocked", "Evidence|incomplete", "Check|failed"} {
		texts[key] = true
	}
	delete(texts, "N ") // Joined with a noun in the code.
	for text := range texts {
		if _, ok := ukrainian[text]; !ok {
			t.Errorf("no translation for %q", text)
		}
	}
	// Text outside the functions above would stay English.
	bare := regexp.MustCompile(`(?s)<script>.*|<style>.*?</style>|\{\{.*?\}\}`).ReplaceAllString(page, "")
	for _, m := range regexp.MustCompile(`>\s*([A-Z][a-z]+[^<>]*)<`).FindAllStringSubmatch(bare, -1) {
		t.Errorf("untranslated text %q", m[1])
	}
}

// Reported values come from many places in the code. Read them from there.
func TestEvidenceIsTranslated(t *testing.T) {
	files, _ := filepath.Glob("*.go")
	var code []string
	for _, file := range files {
		if !strings.HasSuffix(file, "_test.go") {
			code = append(code, file)
		}
	}
	source := read(t, code...)
	values := map[string]bool{}
	for _, pattern := range []string{
		`\b(?:unknown|closed|failure)\("([^"%]+)"\)`, `observed\([^"\n]+, "([^"%]+)"\)`,
		`(?:Problem|LangProblem|Issue|Reason|Fatal|problem):?\s*:?=?\s*"([a-zA-Z][^"%]+)"`,
		`(?:f|own)\.Index = "([^"]+)"`, `report\((?:m, )?"([^"%]+)"\)`, `return "(?:fail|unknown)", "([^"]+)"\n`,
		`return "", "([^"]+)"`, `out = append\(out, "([^"]+)"\)`, `return "((?:different|missing) [pP]roduct|invalid JSON-LD)"`,
	} {
		found := regexp.MustCompile(pattern).FindAllStringSubmatch(source, -1)
		if len(found) == 0 {
			t.Errorf("nothing matches %s", pattern)
		}
		for _, m := range found {
			values[m[1]] = true
		}
	}
	delete(values, "limit") // Never shown, it only marks an unfinished list.
	// Values with an address or a number.
	const hash = "0123456789abcdef01234567"
	for _, text := range []string{
		"1 HTML → https://shop.example/a", "3 HTML tags (first /a) [evidence " + hash + "]", "HTTP Link conflicts: [wrong origin " + hash + "] [evidence " + hash + "]",
		"HTML head ×1 · HTTP Link ×0 · target HTTP 404", "chain → [unlisted " + hash + "]", "301 → [multiple Location headers: 2, evidence " + hash + "]",
		"302 → [relative URL " + hash + "]", "[invalid URL " + hash + "]", "staging closed by meta noindex", "production unavailable (HTTP 503)", "sitemap HTTP 404 [evidence " + hash + "]",
		"2 files · 7199 entries", "SKU entries in sitemap: 4 [evidence " + hash + "]", "3 SKU links · [unlisted SKU] [evidence " + hash + "]", "page marker shop",
		"reciprocal tea", "incorrect/missing uk → /ua/", "conflicting en returns from /ua/", "no return from /ua/ [evidence " + hash + "]", "wrong price [evidence " + hash + "]",
		"Checks left for the live site: 6.", "Waiver T-1 · Igor · moved later through 2027-02-01 UTC",
		"row 3 already sends this address to /tea/", "redirect chain, point this row at /tea/", "5 addresses lead to the home page, Google may treat them as missing pages",
		"the live site does not open the old address: HTTP 404", "the live site does not open the old address: already redirects, HTTP 301", "old address: not an address", "new address: an address of another site",
	} {
		values[text] = true
	}
	for _, check := range []string{"robots", "indexing", "sitemap", "links"} {
		for _, expect := range checks[check] {
			if expect != "noindex" {
				values[expect] = true
			}
		}
	}
	english := regexp.MustCompile(`(?i)\b(the|of|from|first|target|site|closed|missing|invalid|address|evidence|entries|files|price|live|row|unlisted)\b`)
	for text := range values {
		got := evidence("uk", text)
		if !cyrillic.MatchString(got) || english.MatchString(strings.ReplaceAll(got, "https://", "")) {
			t.Errorf("%q became %q", text, got)
		}
		if evidence("en", text) != text {
			t.Errorf("English changed %q", text)
		}
	}
}

func TestFixList(t *testing.T) {
	r := Result{Code: 1, Verdict: "BLOCKED", Profile: "shop", Time: "2027-01-02T10:00:00Z", Rows: []Row{
		{URL: "/old/", Rule: "HTTP", Check: "http", Before: "200", Expected: "301 → /new/", Actual: "404", State: "fail", Decision: "block"},
		{URL: "/old2/", Rule: "HTTP", Check: "http", Before: "200", Expected: "301 → /new2/", Actual: "301 → / [evidence 0123456789abcdef01234567]", State: "fail", Decision: "block"},
		{URL: "/old3/", Check: "http", Expected: "301 → /new3/", Actual: "302 → /new3/", State: "fail", Decision: "block"},
		{URL: "/gone/", Check: "http", Expected: "200", Actual: "404", State: "fail", Decision: "block"},
		{URL: "/guide/", Role: "new", Check: "http", Expected: "200", Actual: "404", State: "fail", Decision: "block"},
		{URL: "/busy/", Check: "http", Expected: "200", Actual: "503", State: "fail", Decision: "block"},
		{URL: "/tea/a/", Check: "canonical", Expected: "1 HTML → https://shop.example/tea/a/", Actual: "/tea/", State: "fail", Decision: "block"},
		{URL: "/tea/b/", Check: "canonical", Expected: "1 HTML → https://shop.example/tea/b/", Actual: "/tea/", State: "fail", Decision: "block"},
		{URL: "/tea/c/", Check: "canonical", Expected: "1 HTML → https://shop.example/tea/c/", Actual: "[unlisted 0123456789abcdef01234567]", State: "fail", Decision: "block"},
		{URL: "/hidden/", Check: "indexing", Expected: "open", Actual: "meta noindex", State: "fail", Decision: "warning"},
		{URL: "/slow/", Check: "http", Expected: "200", Actual: "network error or timeout", State: "unknown", Decision: "unknown"},
		{URL: "/late/", Check: "robots", Expected: "allow", Actual: "staging closed by robots.txt", State: "closed", Decision: "deferred"},
		{URL: "/fine/", Check: "http", Expected: "200", Actual: "200", State: "pass", Decision: "pass"},
	}}
	var got []string
	for _, v := range r.Fixes("en") {
		got = append(got, v.Level+" "+v.Title+" "+v.Items[0].URL)
	}
	want := []string{
		"block The server returns an error /busy/", "block The page is missing from the new site /gone/", "block The new page does not open /guide/", "block The old address has no redirect /old/",
		"block The redirect leads to the wrong address /old2/", "block The redirect has another code /old3/", "block Canonical names the wrong page /tea/a/",
		"unknown The check could not read the page /slow/", "warning The page is closed to Google /hidden/",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("fixes:\n%s", strings.Join(got, "\n"))
	}
	text := r.FixList("uk")
	for _, line := range []string{
		"Запуск зупинено. 7 нових помилок і 2 незавершені зміни.", "02.01.2027, 10:00 UTC", "має бути: HTTP 301 → /new/", "зараз: HTTP 301 → / (головна)", "зараз: адреса поза списком",
		"має бути: https://shop.example/tea/c/", "Усі вони в розділі /tea/", "зараз: сайт не відповів", "НЕ ЗУПИНЯЄ ЗАПУСК", "Як перевірити: Відкрийте адресу командою curl -I", "має пройти правило HTTP.",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("no %q in\n%s", line, text)
		}
	}
	if strings.Contains(text, "/late/") || strings.Contains(text, "/fine/") || strings.Contains(text, "0123456789") {
		t.Errorf("noise in the list:\n%s", text)
	}
	dir := t.TempDir()
	if err := r.Write(dir, "uk"); err != nil {
		t.Fatal(err)
	}
	page := read(t, filepath.Join(dir, "report.html"))
	for _, v := range []string{`<html lang="uk">`, "Запуск <em>зупинено</em>", "Що виправити", "Старий сайт", "U+0400-045F"} {
		if !strings.Contains(page, v) {
			t.Errorf("no %q in the Ukrainian report", v)
		}
	}
	if saved := read(t, filepath.Join(dir, "result.json"), filepath.Join(dir, "summary.md")); cyrillic.MatchString(saved) {
		t.Error("the files for programs must stay in English")
	}
	if !strings.HasPrefix(read(t, filepath.Join(dir, FixFile)), "\ufeffSEO Release Guard · shop\r\nЗапуск зупинено. 7 нових помилок і 2 незавершені зміни.\r\n") {
		t.Error("the list should open in Notepad as it is")
	}
	r.Code, r.Verdict, r.Rows = 0, "PASSED", nil
	if err := r.Write(dir, "en"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, FixFile)); !os.IsNotExist(err) {
		t.Error("the list of an earlier run is still there")
	}
	if page = read(t, filepath.Join(dir, "report.html")); cyrillic.MatchString(page) || strings.Contains(page, "What to fix") {
		t.Error("a passed English report needs neither translation nor fixes")
	}
	if r.Write(dir, "de") == nil {
		t.Error("unknown language accepted")
	}
}
