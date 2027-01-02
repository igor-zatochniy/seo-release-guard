// Command seo-guard is a portable SEO release gate.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/igor-zatochniy/seo-release-guard/examples/storefront"
	"github.com/igor-zatochniy/seo-release-guard/internal/fixture"
	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
)

const usage = `SEO Release Guard
  seo-guard demo [--scenario partial|fixed|rollback|unchanged] [--out out]
  seo-guard init --production URL [--config guard.yaml] [--pages 300] [--sitemap /sitemap.xml] [--redirects old-new.csv]
  seo-guard validate|plan --config guard.yaml
  seo-guard check --config guard.yaml --production URL --candidate URL [--build ID --baseline-build ID]
  seo-guard check --config guard.yaml --baseline FILE --candidate URL [--build ID]
  seo-guard check ... --staging-closed   when robots.txt or noindex closes the preview on purpose
  seo-guard replay --config guard.yaml --baseline FILE --snapshot FILE
  seo-guard check|replay|demo|init ... --lang uk   report and lists for the client in Ukrainian
  seo-guard explain --result out/result.json --case CASE
  seo-guard version

Exit codes: 0 passed, 1 blocked, 2 inconclusive, 3 invalid input or execution error.
Use a subcommand with --help for flag descriptions.`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	code, e := start(ctx, os.Args[1:], desktopOpener)
	stop()
	if e != nil {
		fmt.Fprintln(os.Stderr, "seo-guard:", e)
		code = 3
	}
	os.Exit(code)
}

// A Windows launch from Explorer has a temporary console. Give the user a
// local example they can inspect after it closes. Never open a real scan.
func start(ctx context.Context, args []string, detect func() func(string) error) (int, error) {
	if len(args) != 0 {
		return run(ctx, args)
	}
	open := detect()
	if open == nil {
		return run(ctx, args)
	}
	dir, err := os.MkdirTemp("", "seo-guard-demo-")
	if err != nil {
		return 3, err
	}
	code, err := run(ctx, []string{"demo", "--scenario", "partial", "--out", dir})
	if err != nil {
		return 3, err
	}
	if err := open(filepath.Join(dir, "report.html")); err != nil {
		return 3, err
	}
	return code, nil
}

func run(ctx context.Context, args []string) (int, error) {
	if len(args) == 0 || slices.Contains([]string{"-h", "--help", "help"}, args[0]) {
		fmt.Println(usage)
		return 0, nil
	}
	cmd := args[0]
	if cmd == "version" {
		fmt.Println(guard.Version)
		return 0, nil
	}
	if !slices.Contains([]string{"init", "validate", "plan", "demo", "check", "replay", "explain"}, cmd) {
		return 3, errors.New("unknown command, see --help")
	}
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	config := f.String("config", "guard.yaml", "policy file")
	dir := f.String("out", "out", "report directory for this run")
	prod := f.String("production", "", "baseline origin")
	cand := f.String("candidate", "", "candidate origin")
	build := f.String("build", "", "expected candidate release ID")
	prev := f.String("baseline-build", "", "expected production release ID")
	saved := f.String("baseline", "", "saved baseline JSON")
	snapshot := f.String("snapshot", "", "candidate snapshot for offline replay")
	age := f.Duration("max-age", 24*time.Hour, "maximum baseline age for check")
	deadline := f.Duration("deadline", 0, "total scan deadline (default: 3 minutes, more for a large catalog)")
	strict := f.Bool("require-ui", false, "promote variant_ui checks to mandatory")
	scenario := f.String("scenario", "partial", "demo scenario: "+strings.Join(fixture.Scenarios, ", "))
	file := f.String("result", "out/result.json", "saved report for explain")
	id := f.String("case", "", "inventory ID to explain")
	pages := f.Int("pages", 300, "init: most pages to select from the sitemap")
	sitemap := f.String("sitemap", "", "init: sitemap path, several separated by commas (default: from robots.txt)")
	table := f.String("redirects", "", "init: CSV with an old and a new address in each row")
	moveStatus := f.Int("redirect-status", 301, "init: expected redirect code, for example 308 for Next.js")
	force := f.Bool("force", false, "init: replace an existing contract")
	lang := f.String("lang", "en", "report language: "+strings.Join(guard.Languages, ", "))
	o := guard.Defaults()
	f.BoolVar(&o.Local, "local", false, "only allow literal loopback origins")
	f.BoolVar(&o.AmbiguousHeaders, "ambiguous-headers", false, "treat preview header noindex as unattributed")
	stagingClosed := f.Bool("staging-closed", false, "check: the candidate is closed to crawlers on purpose (robots.txt or noindex on every page)")
	f.IntVar(&o.Workers, "workers", o.Workers, "per-origin workers")
	f.IntVar(&o.RPS, "rps", o.RPS, "per-origin requests per second")
	f.IntVar(&o.Retries, "retries", o.Retries, "temporary failure retries")
	f.DurationVar(&o.Timeout, "timeout", o.Timeout, "timeout per request")
	f.StringVar(&o.BrowserScript, "browser-script", "", "trusted Playwright adapter file")
	if e := f.Parse(args[1:]); e != nil {
		if errors.Is(e, flag.ErrHelp) {
			return 0, nil
		}
		return 3, e
	}
	if f.NArg() != 0 {
		return 3, errors.New("unexpected positional argument")
	}
	if !slices.Contains(guard.Languages, *lang) {
		return 3, fmt.Errorf("the report language must be one of: %s", strings.Join(guard.Languages, ", "))
	}
	if *deadline < 0 {
		return 3, errors.New("deadline must be positive")
	}
	if cmd == "init" {
		if *prod == "" {
			return 3, errors.New("init needs --production with the address of the live site")
		}
		o.Authorization = os.Getenv("SEO_GUARD_PRODUCTION_AUTH")
		return initContract(ctx, *prod, *config, *sitemap, *table, *lang, *moveStatus, *pages, *force, *deadline, o)
	}
	if cmd == "explain" {
		var r guard.Result
		if e := guard.ReadJSON(*file, &r); e != nil {
			return 3, e
		}
		found := false
		for _, row := range r.Rows {
			if row.Case == *id {
				found = true
				if row.Evidence != "" {
					fmt.Println(row.Evidence)
				}
				fmt.Printf("%s · %s · %s · %s\n  expected    %s\n  production  %s\n  candidate   %s\n", row.URL, row.Rule, row.Decision, row.Change, row.Expected, row.Before, row.Actual)
			}
		}
		if !found {
			return 3, errors.New("case not found")
		}
		return 0, nil
	}
	var p *guard.Plan
	var err error
	if cmd == "demo" {
		p, err = guard.Parse(storefront.YAML, storefront.CSV)
	} else {
		p, err = guard.Load(*config)
	}
	if err != nil {
		return 3, err
	}
	if *strict && !p.RequireBrowser() {
		return 3, errors.New("no variant_ui rule")
	}
	switch cmd {
	case "validate":
		fmt.Printf("Valid · %s · %d cases · %d rules · %s\n", p.Policy.Profile, len(p.Cases), len(p.Policy.Rules), p.Hash)
		return 0, nil
	case "plan":
		type entry struct {
			ID, Role, URL, SelectedBy string
			Rules                     []string
		}
		var entries []entry
		assigned := p.RulesByCase()
		for _, c := range p.Cases {
			item := entry{ID: c.ID, Role: c.Role, URL: p.Display(c.Path), Rules: assigned[c.ID], SelectedBy: p.SelectedBy[c.ID]}
			if item.SelectedBy == "" {
				item.SelectedBy = "inventory"
			}
			entries = append(entries, item)
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return 0, encoder.Encode(struct {
			Hash  string
			Pages []entry
		}{p.Hash, entries})
	}
	if *deadline == 0 {
		*deadline = scanTime(len(p.Cases), o.RPS)
	}
	ctx, cancel := context.WithTimeout(ctx, *deadline)
	defer cancel()
	var a, b guard.Snapshot
	now := time.Now().UTC()
	if cmd == "demo" {
		if !slices.Contains(fixture.Scenarios, *scenario) {
			return 3, errors.New("unknown demo scenario")
		}
		baseline := "unchanged"
		if *scenario == "rollback" {
			baseline = "fixed"
		}
		*prev = "demo-" + baseline
		*build = "demo-" + *scenario
		live := httptest.NewServer(fixture.Store(p, baseline, *prev))
		defer live.Close()
		preview := httptest.NewServer(fixture.Store(p, *scenario, *build))
		defer preview.Close()
		*prod = live.URL
		*cand = preview.URL
		o.Local = true
		o.RPS = 300
		o.Retries = 0
		*saved = ""
	}
	if cmd == "replay" {
		if *saved == "" || *snapshot == "" {
			return 3, errors.New("replay requires --baseline and --snapshot")
		}
		if err = guard.ReadJSON(*saved, &a); err != nil {
			return 3, err
		}
		if err = guard.ReadJSON(*snapshot, &b); err != nil {
			return 3, err
		}
		if *prev != "" && a.Build != *prev {
			return 3, errors.New("baseline snapshot does not match --baseline-build")
		}
		if *build != "" && b.Build != *build {
			return 3, errors.New("candidate snapshot does not match --build")
		}
		now, err = time.Parse(time.RFC3339, b.Time)
		if err != nil {
			return 3, err
		}
		fmt.Println("Offline replay · diagnostic only")
	} else {
		if *cand == "" || (*prod == "") == (*saved == "") {
			return 3, errors.New("supply --candidate and exactly one of --production or --baseline")
		}
		if *saved != "" {
			if err = guard.ReadJSON(*saved, &a); err != nil {
				return 3, err
			}
			t, e := time.Parse(time.RFC3339, a.Time)
			if e != nil || *age <= 0 || now.Sub(t) > *age || t.After(now.Add(time.Minute)) || a.PlanHash != p.Hash || a.Fatal != "" || *prev != "" && a.Build != *prev {
				return 3, errors.New("stale or incompatible baseline")
			}
		} else {
			left, _ := guard.Origin(*prod)
			right, _ := guard.Origin(*cand)
			if left == right {
				return 3, errors.New("production and candidate must be distinct origins")
			}
		}
		var leftErr error
		done := make(chan struct{})
		go func() {
			defer close(done)
			if *saved == "" {
				opts := o
				opts.AmbiguousHeaders = false
				if cmd == "check" {
					opts.Authorization = os.Getenv("SEO_GUARD_PRODUCTION_AUTH")
				}
				a, leftErr = p.Scan(ctx, *prod, *prev, opts)
			}
		}()
		opts := o
		if cmd == "check" {
			opts.Closed = *stagingClosed
			opts.Authorization = os.Getenv("SEO_GUARD_CANDIDATE_AUTH")
		}
		b, err = p.Scan(ctx, *cand, *build, opts)
		if err != nil {
			cancel()
		}
		<-done
		if err != nil {
			return 3, err
		}
		if leftErr != nil {
			return 3, leftErr
		}
		now = time.Now().UTC()
		b.Time = now.Format(time.RFC3339)
		if err = os.MkdirAll(*dir, 0700); err != nil {
			return 3, err
		}
		for _, item := range []struct {
			name  string
			value guard.Snapshot
		}{{"baseline.json", a}, {"candidate.json", b}} {
			if err = guard.SaveJSON(filepath.Join(*dir, item.name), item.value); err != nil {
				return 3, err
			}
		}
	}
	result := p.Evaluate(a, b, now)
	if cmd == "replay" {
		result.Verified = false
	}
	if err = result.Write(*dir, *lang); err != nil {
		return 3, err
	}
	fmt.Print(result.Summary())
	if cmd == "check" && b.Unread() && b.Origin != p.Policy.PublicOrigin {
		fmt.Println("robots.txt closes this candidate. If that is on purpose, repeat the check with --staging-closed.")
	}
	fmt.Println("Report:", filepath.Join(*dir, "report.html"))
	if _, err = os.Stat(filepath.Join(*dir, guard.FixFile)); err == nil {
		fmt.Println("What to fix:", filepath.Join(*dir, guard.FixFile))
	}
	return result.Code, nil
}
