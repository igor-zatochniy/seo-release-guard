package guard

import (
	"bytes"
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

//go:embed report.html report/*
var reportFiles embed.FS

var reportTemplates = map[string]*template.Template{"en": loadReport("en"), "uk": loadReport("uk")}

func loadReport(lang string) *template.Template {
	face := func(file, extra string) template.CSS {
		font, err := reportFiles.ReadFile("report/" + file)
		if err != nil {
			panic(err)
		}
		return template.CSS(`@font-face{font-family:Inter;src:url(data:font/woff2;base64,` +
			base64.StdEncoding.EncodeToString(font) + `) format("woff2");font-weight:100 900;font-display:swap` + extra + `}`)
	}
	// Only the bundled fonts are trusted CSS. All scan values still pass
	// through html/template's contextual escaping.
	fonts := face("inter.woff2", "")
	words := map[string]string{}
	if lang == "uk" {
		fonts += face("inter-cyrillic.woff2", ";unicode-range:U+0301,U+0400-045F,U+0490-0491,U+04B0-04B1,U+2116")
		words = ukrainian
	}
	return template.Must(template.New("report.html").Funcs(template.FuncMap{
		"lang":     func() string { return lang },
		"fontFace": func() template.CSS { return fonts },
		"words":    func() map[string]string { return words },
		"t": func(text string, values ...any) string {
			if len(values) == 0 {
				return word(lang, text)
			}
			return fmt.Sprintf(word(lang, text), values...)
		},
		"say":   func(text string) string { return evidence(lang, text) },
		"title": func(key string) []string { return strings.Split(word(lang, key), "|") },
		"level": func(name string) string { return word(lang, levels[name]) },
		"names": func() map[string]string { return checkNames },
	}).ParseFS(reportFiles, "report.html", "report/*.css", "report/*.svg", "report/*.js", "report/*.txt"))
}

// FixFile holds the list of fixes next to the report.
const FixFile = "fixes.txt"

func atomicWrite(path string, b []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".guard-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, e = f.Write(b)
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func SaveJSON(file string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil {
		return e
	}
	return atomicWrite(file, append(b, '\n'))
}
func ReadJSON(file string, dst any) error {
	b, e := ReadFile(file, 256<<20)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, dst)
}
func (r Result) comment() string {
	var b strings.Builder
	fmt.Fprintf(&b, "<!-- seo-release-guard:%s -->\n## SEO Release Guard · %s\n\n**%s** · %d/%d candidate responses · %d blockers · %d unverified · %d fixed · %d warnings\n", r.Profile, r.Verdict, r.Profile, r.Received, r.Cases, r.Blockers, r.Unknown, r.Fixed, r.Warnings)
	fmt.Fprintf(&b, "\n%s\n", r.Brief("en"))
	fmt.Fprintf(&b, "\nProduction %d/%d responses · build verified %t · candidate build verified %t\n", r.BaselineReceived, r.Cases, r.BaselineVerified, r.CandidateVerified)
	if r.Build != "" {
		fmt.Fprintf(&b, "\nBuild `%s`\n", r.Build)
	}
	if len(r.Notes) > 0 {
		fmt.Fprintf(&b, "\n%s\n", strings.Join(r.Notes, " "))
	}
	n := 0
	for _, row := range r.Rows {
		if row.Decision != "block" && row.Decision != "unknown" {
			continue
		}
		fmt.Fprintf(&b, "\n- `%s` · `%s` · %s", row.Rule, row.Case, row.Decision)
		n++
		if n == 8 {
			break
		}
	}
	return b.String() + "\n\nSee the workflow artifact for the full URL report.\n"
}

// Write saves the report for people in the given language, and the summary and
// the full result for programs, which never depend on it.
func (r Result) Write(dir, lang string) error {
	page := reportTemplates[lang]
	if page == nil {
		return fmt.Errorf("the report language must be one of: %s", strings.Join(Languages, ", "))
	}
	if e := os.MkdirAll(dir, 0700); e != nil {
		return e
	}
	var b bytes.Buffer
	rows := append([]Row{}, r.Rows...)
	rank := map[string]int{"block": 0, "unknown": 1, "warning": 2, "waived": 3, "deferred": 4, "pass": 5, "skip": 6}
	sort.SliceStable(rows, func(i, j int) bool {
		if a, b := rank[rows[i].Decision], rank[rows[j].Decision]; a != b {
			return a < b
		}
		return rows[i].Change == "fixed" && rows[j].Change != "fixed"
	})
	brief, fixes := r.Brief(lang), r.Fixes(lang)
	report := struct {
		Result
		Brief    Brief
		Metrics  []Metric
		Groups   []fixGroup
		Fixes    []Fix
		Scope    string
		Tasks    []Task
		FixList  string
		Coverage []Coverage
		OneTask  bool // One cause decides, so one task is enough to copy.
		Shown    int  // Counters that a phone has room for.
	}{r, brief, r.metrics(lang, brief), groupFixes(fixes), fixes, "", r.tasks(lang, fixes), r.FixList(lang), r.coverage(lang), false, 0}
	report.OneTask = len(report.Groups) > 0 && len(report.Groups[0].Fixes) == 1
	for _, m := range report.Metrics {
		if m.Shown() {
			report.Shown++
		}
	}
	pages := map[string]bool{}
	for _, fix := range fixes {
		for _, item := range fix.Items {
			pages[item.URL] = true
		}
	}
	report.Scope = fmt.Sprintf(word(lang, "%s, %s"), amount(lang, len(fixes), "cause"), amount(lang, len(pages), "page"))
	for i := range rows {
		row := &rows[i]
		row.Expected, row.Before, row.Actual, row.Evidence = evidence(lang, row.Expected), evidence(lang, row.Before), evidence(lang, row.Actual), evidence(lang, row.Evidence)
	}
	report.Rows = rows
	if e := page.Execute(&b, report); e != nil {
		return e
	}
	// An empty list must not leave the fixes of an earlier run behind.
	list := filepath.Join(dir, FixFile)
	if report.FixList == "" {
		if e := os.Remove(list); e != nil && !os.IsNotExist(e) {
			return e
		}
	} else if e := atomicWrite(list, []byte("\ufeff"+strings.ReplaceAll(report.FixList, "\n", "\r\n"))); e != nil {
		return e
	}
	if e := atomicWrite(filepath.Join(dir, "report.html"), b.Bytes()); e != nil {
		return e
	}
	if e := atomicWrite(filepath.Join(dir, "summary.md"), []byte(r.comment())); e != nil {
		return e
	}
	// The result is written last so publishing failures never produce a new pass.
	return SaveJSON(filepath.Join(dir, "result.json"), r)
}
