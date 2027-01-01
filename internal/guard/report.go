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

var reportTemplate = loadReport()

func loadReport() *template.Template {
	font, err := reportFiles.ReadFile("report/inter.woff2")
	if err != nil {
		panic(err)
	}
	// Only the bundled font is trusted CSS. All scan values still pass
	// through html/template's contextual escaping.
	face := template.CSS(`@font-face{font-family:Inter;src:url(data:font/woff2;base64,` +
		base64.StdEncoding.EncodeToString(font) + `) format("woff2");font-weight:100 900;font-display:swap}`)
	return template.Must(template.New("report.html").Funcs(template.FuncMap{
		"fontFace": func() template.CSS { return face },
	}).ParseFS(reportFiles, "report.html", "report/*.css", "report/*.svg", "report/*.js", "report/*.txt"))
}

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
	b, e := readFile(file, 256<<20)
	if e != nil {
		return e
	}
	return json.Unmarshal(b, dst)
}
func (r Result) comment() string {
	var b strings.Builder
	fmt.Fprintf(&b, "<!-- seo-release-guard:%s -->\n## SEO Release Guard · %s\n\n**%s** · %d/%d candidate responses · %d blockers · %d unverified · %d fixed · %d warnings\n", r.Profile, r.Verdict, r.Profile, r.Received, r.Cases, r.Blockers, r.Unknown, r.Fixed, r.Warnings)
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

func (r Result) Write(dir string) error {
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
	report := r
	report.Rows = rows
	if e := reportTemplate.Execute(&b, report); e != nil {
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
