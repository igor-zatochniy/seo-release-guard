package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/igor-zatochniy/seo-release-guard/internal/guard"
)

const defaultDeadline = 3 * time.Minute

// scanTime leaves room for sitemaps, slow answers and a retry on top of the
// request rate. It never goes below the default deadline of a check.
func scanTime(pages, rps int) time.Duration {
	need := time.Duration(pages/max(rps, 1)) * time.Second
	return max(defaultDeadline, (need*3/2 + time.Minute).Round(time.Minute))
}

// initContract writes guard.yaml and catalog.csv side by side and never
// touches an existing contract unless asked to.
func initContract(ctx context.Context, origin, config, sitemap, table, lang string, status, pages int, force bool, deadline time.Duration, o guard.Options) (int, error) {
	catalog := filepath.Join(filepath.Dir(config), "catalog.csv")
	if filepath.Base(config) == "catalog.csv" {
		return 3, errors.New("--config names the policy, the catalog is saved next to it as catalog.csv")
	}
	for _, file := range []string{config, catalog} {
		if _, err := os.Lstat(file); err == nil && !force {
			return 3, fmt.Errorf("%s already exists, choose another --config or add --force", file)
		} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return 3, err
		}
	}
	var sitemaps []string
	for _, v := range strings.Split(sitemap, ",") {
		if v = strings.TrimSpace(v); v != "" {
			sitemaps = append(sitemaps, v)
		}
	}
	var moves guard.Moves
	if table != "" {
		raw, err := guard.ReadFile(table, 32<<20)
		if err == nil {
			moves, err = guard.ReadMoves(raw, origin, status)
		}
		if err != nil {
			return 3, err
		}
	}
	if deadline == 0 {
		deadline = scanTime(pages+len(moves.Rows), o.RPS)
	}
	ctx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	fmt.Printf("Reading the sitemap and up to %d live pages, %d requests per second...\n", pages+len(moves.Rows), o.RPS)
	d, err := guard.NewDraft(ctx, origin, sitemaps, pages, moves, o)
	if err != nil {
		return 3, err
	}
	if err = os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
		return 3, err
	}
	for _, item := range []struct {
		file string
		data []byte
	}{{catalog, d.CSV}, {config, d.YAML}} {
		if err = os.WriteFile(item.file, item.data, 0o644); err != nil {
			return 3, err
		}
	}
	review := filepath.Join(filepath.Dir(config), "redirects-review.csv")
	if len(d.Table)+len(d.Forgotten) > 0 {
		if err = os.WriteFile(review, d.Review(lang), 0o644); err != nil {
			return 3, err
		}
	} else if err = os.Remove(review); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return 3, err
	}
	roles := map[string]int{}
	for _, c := range d.Plan.Cases {
		roles[c.Role]++
	}
	var types []string
	for _, role := range []string{"home", "category", "product", "page", "blog", "moved", "new", "removed"} {
		if roles[role] > 0 {
			types = append(types, fmt.Sprintf("%s %d", role, roles[role]))
		}
	}
	fmt.Printf("\nSaved %s and %s\n%d addresses (%s), %d rules. The sitemap lists %d pages\n", config, catalog,
		len(d.Plan.Cases), strings.Join(types, ", "), len(d.Plan.Policy.Rules), d.Found)
	if moves.NewSite != "" {
		fmt.Printf("\nThe table leads to %s. Only paths are compared. If the domain changes too, set public_origin in %s to the new address\n", moves.NewSite, config)
	}
	var rows []guard.Finding
	for _, v := range d.Table {
		name := v.Old
		if v.Row > 0 {
			name = fmt.Sprintf("row %d  %s", v.Row, v.Old)
		}
		rows = append(rows, guard.Finding{Path: name, Reason: v.Problem})
	}
	list("\nCorrect these rows of the redirect table:", rows)
	list("\nThese pages are missing from the table, although most of their folder moves:", d.Forgotten)
	if len(d.Table)+len(d.Forgotten) > 0 {
		fmt.Println("The full list is in", review)
	}
	list("\nLeft out, check them by hand:", d.Skipped)
	list("\nThe live site already fails here, so the contract reports these as warnings:", d.Existing)
	dir := filepath.Dir(config)
	// PowerShell only runs a program from the current folder with its path.
	program := "seo-guard"
	if runtime.GOOS == "windows" {
		program = `.\seo-guard.exe`
	}
	report := ""
	if lang != "en" {
		report = " --lang " + lang
	}
	fmt.Printf(`
Before the release, add --staging-closed if the preview is closed to crawlers:
  %[6]s check --config %[1]s --production %[2]s --candidate PREVIEW_URL%[7]s --out %[3]s
Right after the release, with the same contract:
  %[6]s check --config %[1]s --baseline %[4]s --max-age 720h --candidate %[2]s%[7]s --out %[5]s
`, quoted(config), d.Plan.Policy.PublicOrigin, quoted(filepath.Join(dir, "before")),
		quoted(filepath.Join(dir, "before", "baseline.json")), quoted(filepath.Join(dir, "after")), program, report)
	return 0, nil
}

func quoted(path string) string {
	if strings.ContainsAny(path, " \t&()'") {
		return `"` + path + `"`
	}
	return path
}

func list(title string, items []guard.Finding) {
	if len(items) == 0 {
		return
	}
	fmt.Println(title)
	for i, item := range items {
		if i == 10 {
			fmt.Printf("  and %d more\n", len(items)-i)
			return
		}
		fmt.Printf("  %s  %s\n", item.Path, item.Reason)
	}
}
