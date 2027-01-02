package guard

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

type Row struct {
	Evidence                                          string `json:",omitempty"`
	Rule, Case, Role, URL, Check, Mode, Severity      string
	Expected, Before, Actual, State, Change, Decision string
}
type Result struct {
	Inventory                                                                        int
	Schema                                                                           int
	Version, Profile, PlanHash, Build, BaselineBuild, Time, Verdict, Reason          string
	Code, Cases, Received, Requests, Blockers, Unknown, Fixed, Warnings, Regressions int
	Verified                                                                         bool
	BaselineVerified, CandidateVerified                                              bool
	BaselineReceived                                                                 int
	Deferred                                                                         int      `json:",omitempty"`
	Notes                                                                            []string `json:",omitempty"`
	Rows                                                                             []Row
}
type observation struct{ state, actual string }

func unknown(s string) observation { return observation{"unknown", s} }

// closed marks evidence that a declared closed preview cannot provide.
func closed(s string) observation { return observation{"closed", s} }
func observed(ok bool, s string) observation {
	if ok {
		return observation{"pass", s}
	}
	return observation{"fail", s}
}
func (p *Plan) expected(r Rule, c Case) string {
	switch r.Check {
	case "http":
		m := fmt.Sprint(c.Status)
		if c.Redirect != "" {
			m += " → " + p.target(c.Redirect)
		}
		return m
	case "canonical":
		id := c.ID
		if c.Parent != "" {
			id = c.Parent
		}
		return "1 HTML → " + p.Policy.PublicOrigin + p.target(id)
	case "product":
		return "Product · " + c.Product
	case "variant_ui":
		return c.SKU + " · " + c.Price + " " + c.Currency
	case "marker":
		return "page marker " + c.Marker
	case "hreflang":
		return "reciprocal " + c.Group
	}
	return r.Expect
}

func (p *Plan) observe(s Snapshot, r Rule, c Case) observation {
	f, ok := s.Pages[c.ID]
	if r.Check == "sitemap" {
		m := s.Sitemap
		if r.Expect == "clean" {
			if m.SKUCount > 0 {
				if m.SKUHash == "" {
					return unknown("missing sitemap SKU evidence")
				}
				reason := fmt.Sprintf("SKU entries in sitemap: %d [evidence %s]", m.SKUCount, m.SKUHash)
				if m.Issue != "" {
					reason = m.Issue + " · " + reason
				}
				return observed(false, reason)
			}
			if m.Issue != "" {
				return observed(false, m.Issue)
			}
			if !m.Complete {
				return unknown("incomplete sitemap")
			}
			return observed(true, fmt.Sprintf("%d files · %d entries", m.Files, m.Entries))
		}
		if m.Listed[c.ID] {
			return observed(r.Expect == "present", "present")
		}
		if !m.Complete {
			return unknown("incomplete sitemap")
		}
		return observed(r.Expect == "absent", "absent")
	}
	if !ok {
		return unknown("no observation")
	}
	if r.Check == "robots" {
		if f.Robots == "" {
			return unknown("no robots policy")
		}
		if s.Closed != nil && s.Closed.Robots {
			return closed("staging closed by robots.txt")
		}
		return observed(f.Robots == r.Expect, f.Robots)
	}
	if f.Problem != "" || f.Status == 0 {
		return unknown(f.Problem)
	}
	if r.Check == "http" {
		a := fmt.Sprint(f.Status)
		if f.Status >= 300 && f.Status < 400 {
			a += " → " + p.target(f.Location)
			// Display URLs may redact values or normalize escapes. Bind
			// exceptions to the precise destination of a failed redirect.
			if target, ok := p.ByID[f.Location]; ok && (f.Status != c.Status || c.Redirect != f.Location) {
				a += " [evidence " + digest([]byte(target.Path))[:24] + "]"
			}
		}
		return observed(f.Status == c.Status && c.Redirect == f.Location, a)
	}
	if f.Status != 200 {
		return observation{"skip", "requires HTTP 200"}
	}
	if !f.HTML {
		return unknown("incomplete HTML")
	}
	if c.Marker != "" && !f.Marker && r.Check != "marker" {
		return unknown("unexpected template or login page")
	}
	switch r.Check {
	case "canonical":
		state, a := p.canon(f, c)
		return observation{state, a}
	case "indexing":
		if f.Index == "" {
			return unknown("unattributed noindex header")
		}
		if s.Closed != nil && f.Index != "open" {
			own := s.Closed.noindex(f.Index)
			if own == "" {
				return closed("staging closed by " + f.Index)
			}
			return observed(r.Expect == "noindex", own)
		}
		return observed((f.Index == "open") == (r.Expect == "open"), f.Index)
	case "links":
		if f.LinksLimited {
			return unknown("link resolution limit")
		}
		if f.Links > 0 {
			if f.SKUHash == "" {
				return unknown("incomplete SKU link evidence")
			}
			return observed(false, fmt.Sprintf("%d SKU links · %s [evidence %s]", f.Links, f.FirstSKU, f.SKUHash))
		}
		return observed(true, "no SKU links")
	case "marker":
		if f.Marker {
			return observed(true, c.Marker)
		}
		return unknown("page identity not confirmed")
	case "product":
		if f.Product == "unknown" || f.Product == "" {
			return unknown("incomplete or ambiguous JSON-LD")
		}
		if f.Product == "different product" || f.Product == "invalid JSON-LD" {
			if f.ProductHash == "" {
				return unknown("missing product evidence")
			}
			return observed(false, f.Product+" [evidence "+f.ProductHash+"]")
		}
		return observed(f.Product == "main", f.Product)
	case "variant_ui":
		if f.UI == "" {
			return unknown("browser observation missing")
		}
		if f.UI != "selected" && !uiMismatch.MatchString(f.UI) {
			return unknown("incomplete browser evidence")
		}
		return observed(f.UI == "selected", f.UI)
	case "hreflang":
		if f.LangProblem == "limit" {
			return unknown("too many alternates")
		}
		expected := p.Groups[c.Group]
		// A description names the first broken edge. Bind it to the actual
		// outgoing links and their returns so a changed failure cannot be
		// mistaken for an unchanged one, including under a waiver.
		failure := func(description string) observation {
			outgoing := make(map[string]string, len(f.Alternates))
			returns := make(map[string]string)
			for lang, id := range f.Alternates {
				outgoing[lang] = p.referenceKey(id)
				if p.ByPath[expected[lang]].ID == id {
					returns[lang] = p.referenceKey(s.Pages[id].Alternates[c.Locale])
				}
			}
			edges := []any{outgoing, returns}
			if f.InvalidLangHash != "" {
				edges = append(edges, f.InvalidLangHash)
			}
			data, _ := json.Marshal(edges)
			return observed(false, description+" [evidence "+digest(data)[:24]+"]")
		}
		if f.LangProblem != "" {
			return failure(f.LangProblem)
		}
		langs := make([]string, 0, len(expected))
		for lang := range expected {
			langs = append(langs, lang)
		}
		slices.Sort(langs)
		missing := false
		for _, lang := range langs {
			other := p.ByPath[expected[lang]]
			if f.Alternates[lang] != other.ID {
				return failure("incorrect/missing " + lang + " → " + p.target(other.ID))
			}
			alt := s.Pages[other.ID]
			if alt.Problem != "" || !alt.HTML || alt.Status != 200 || alt.LangProblem == "limit" || other.Marker != "" && !alt.Marker {
				missing = true
				continue
			}
			if strings.HasPrefix(alt.Alternates[c.Locale], conflictingAlternate) {
				return failure("conflicting " + c.Locale + " returns from " + p.target(other.ID))
			}
			if alt.Alternates[c.Locale] != c.ID {
				return failure("no return from " + p.target(other.ID))
			}
		}
		for lang, id := range f.Alternates {
			if lang != "x-default" && expected[lang] == "" || p.ByID[id].ID == "" {
				return failure("unexpected or unlisted alternate")
			}
		}
		if missing {
			return unknown("alternate not verified")
		}
		return observed(true, "reciprocal")
	}
	return unknown("unsupported check")
}

func unavailableStatus(status int) bool {
	return status == 408 || status >= 500
}

func (p *Plan) Evaluate(base, candidate Snapshot, now time.Time) Result {
	res := Result{
		Schema: 1, Version: Version, Profile: p.Policy.Profile, PlanHash: p.Hash,
		Build: candidate.Build, BaselineBuild: base.Build, Time: now.UTC().Format(time.RFC3339),
		Cases: len(p.Cases), Requests: int(base.Requests + candidate.Requests),
		BaselineVerified: base.Verified && base.Fatal == "", CandidateVerified: candidate.Verified && candidate.Fatal == "",
	}
	res.Inventory = p.Policy.RequiredCases
	// Keep responses already collected even when build verification stops
	// a scan. Count only pages belonging to the current plan.
	for _, c := range p.Cases {
		if f := base.Pages[c.ID]; f.Problem == "" && f.Status != 0 && !unavailableStatus(f.Status) {
			res.BaselineReceived++
		}
		if f := candidate.Pages[c.ID]; f.Problem == "" && f.Status != 0 {
			res.Received++
		}
	}
	for _, s := range []Snapshot{base, candidate} {
		if s.Schema != 1 || s.PlanHash != p.Hash || s.Fatal != "" || p.Policy.BuildHeader != "" && s.Build == "" {
			res.Code = 3
			res.Verdict = "ERROR"
			res.Reason = "snapshot incompatible with plan"
			if s.Fatal != "" {
				res.Reason = s.Fatal
			}
			return res
		}
	}
	missingBuild := p.Policy.BuildHeader != "" && (!base.Verified || !candidate.Verified)
	res.Verified = p.Policy.BuildHeader != "" && !missingBuild && res.BaselineReceived == res.Cases && res.Received == res.Cases && candidate.Closed == nil
	waivedHTTP := make(map[string]bool)
	needsEvidence := make(map[string]bool, len(p.Policy.Rules))
	targets := make(map[string]bool)
	for _, c := range p.Cases {
		if c.Redirect != "" {
			targets[c.Redirect] = true
		}
	}
	for _, r := range p.Policy.Rules {
		blocking := r.Mode != "observe" && r.Severity == "critical"
		// A warning can require evidence without blocking known defects.
		needsEvidence[r.ID] = blocking || r.Mode != "observe" && r.OnUnknown == "stop"
		var fail, missingEvidence []int
		for _, id := range p.Matches[r.ID] {
			c := p.ByID[id]
			before, after := p.observe(base, r, c), p.observe(candidate, r, c)
			if status := base.Pages[id].Status; r.Check == "http" && unavailableStatus(status) {
				before = unknown(fmt.Sprintf("production unavailable (HTTP %d)", status))
			}
			if r.Check == "sitemap" && base.Sitemap.Unavailable {
				before = unknown("production sitemap unavailable")
			} else if r.Check == "sitemap" && r.Expect == "clean" && !base.Sitemap.Complete {
				// A known SKU in a partial scan does not establish the full
				// baseline, even when every fetched file responded.
				before = unknown("incomplete production sitemap")
			}
			row := Row{Rule: r.ID, Case: id, URL: p.Display(c.Path), Role: c.Role, Check: r.Check, Severity: r.Severity, Mode: r.Mode, Expected: p.expected(r, c), Before: before.actual, Actual: after.actual, State: after.state, Decision: "pass", Change: "stable"}
			if r.Check == "canonical" && candidate.Pages[id].HTML {
				row.Evidence = p.canonicalEvidence(candidate, c)
			}
			if before.state == "closed" {
				before.state = "unknown"
			}
			if before.state == "unknown" || before.state == "skip" {
				row.Change = "no baseline"
			}
			switch after.state {
			case "skip":
				row.Decision = "skip"
				row.Change = "dependency"
			case "pass":
				old := base.Pages[id].Status
				if r.Check == "http" && (c.Status != 200 && old == 200 || targets[id] && (old == 404 || old == 410)) {
					// A planned move is no repair of the old site.
					row.Change = "allowed"
				} else if before.state == "fail" {
					row.Change = "fixed"
					res.Fixed++
				} else if before.state == "pass" && before.actual != after.actual {
					row.Change = "allowed"
				}
			case "unknown":
				row.Change = "unverified"
				row.Decision = "unknown"
			case "closed":
				row.Change = "unverified"
				row.Decision = "deferred"
			case "fail":
				same := before.actual == after.actual
				switch r.Check {
				case "http":
					a, b := base.Pages[id], candidate.Pages[id]
					same = a.Status == b.Status && a.Location == b.Location
				case "links":
					same = base.Pages[id].SKUHash == candidate.Pages[id].SKUHash
				case "product":
					same = base.Pages[id].Product == candidate.Pages[id].Product && base.Pages[id].ProductHash == candidate.Pages[id].ProductHash
				case "canonical":
					a, b := base.Pages[id], candidate.Pages[id]
					same = slices.Equal(a.Canonical, b.Canonical) && slices.Equal(a.Header, b.Header)
				}
				// A missing sibling might account for all of the missing SKUs.
				// A smaller partial sample does not prove a changed violation.
				subsetUnknown := r.Check == "sitemap" && r.Expect == "clean" &&
					!candidate.Sitemap.Complete && candidate.Sitemap.Issue == "" &&
					candidate.Sitemap.SKUCount < base.Sitemap.SKUCount
				if before.state == "fail" && subsetUnknown {
					row.Change = "unverified"
				} else if before.state == "fail" && same {
					row.Change = "existing"
				} else if before.state == "pass" || before.state == "fail" {
					row.Change = "regression"
					res.Regressions++
				}
				row.Decision = "warning"
				if blocking && (r.Mode == "require" || row.Change == "regression") {
					row.Decision = "block"
				}
				if r.Mode == "no_regression" && row.Change == "no baseline" {
					row.Decision = "unknown"
				}
				for _, x := range p.Policy.Exceptions {
					if x.Rule == r.ID && x.Case == id && x.Actual == after.actual && x.Until >= now.UTC().Format(Day) && row.Decision != "unknown" {
						row.Decision = "waived"
						if r.Check == "http" {
							waivedHTTP[id] = true
						}
						row.Evidence += fmt.Sprintf(" · Waiver %s · %s · %s through %s UTC", x.Ticket, x.Owner, x.Reason, x.Until)
						break
					}
				}
				if row.Decision == "block" {
					fail = append(fail, len(res.Rows))
				}
			}
			// A known finding can coexist with an unavailable sibling file.
			// Do not let a waiver, threshold or unchanged finding hide it.
			incompleteMap := r.Check == "sitemap" && (candidate.Sitemap.Unavailable ||
				r.Expect == "clean" && !candidate.Sitemap.Complete)
			if incompleteMap {
				if row.Evidence != "" {
					row.Evidence += " · "
				}
				row.Evidence += "Candidate sitemap scan incomplete"
			}
			if needsEvidence[r.ID] && (before.state == "unknown" || incompleteMap) {
				missingEvidence = append(missingEvidence, len(res.Rows))
			}
			if row.Decision == "unknown" && !needsEvidence[r.ID] {
				row.Decision = "warning"
			}
			res.Rows = append(res.Rows, row)
		}
		if t := r.Threshold; t != nil {
			count, pct := len(fail) >= t.Count, len(fail)*100 >= t.Percent*len(p.Matches[r.ID])
			if !(t.Operator == "and" && count && pct || t.Operator == "or" && (count || pct)) {
				for _, i := range fail {
					res.Rows[i].Decision = "warning"
				}
			}
		}
		// Thresholds and waivers can relax confirmed violations, never
		// missing evidence from either side. Preserve confirmed blockers.
		for _, i := range missingEvidence {
			if res.Rows[i].Decision != "block" {
				res.Rows[i].Decision = "unknown"
			}
		}
	}
	for i := range res.Rows {
		row := &res.Rows[i]
		// Resolve dependencies after processing all rules. A waiver for
		// the HTTP status cannot stand in for required HTML observations.
		if row.Decision == "skip" && waivedHTTP[row.Case] && needsEvidence[row.Rule] {
			row.Decision = "unknown"
			row.Change = "unverified"
		}
		switch row.Decision {
		case "block":
			res.Blockers++
		case "unknown":
			res.Unknown++
		case "waived", "warning":
			res.Warnings++
		case "deferred":
			res.Deferred++
		}
	}
	res.Notes = candidate.Closed.notes(res.Deferred)
	if missingBuild && res.Unknown == 0 {
		res.Unknown++
	}
	switch {
	case res.Blockers > 0:
		res.Code = 1
		res.Verdict = "BLOCKED"
		res.Reason = "required contract violated"
	case res.Unknown > 0:
		res.Code = 2
		res.Verdict = "INCONCLUSIVE"
		res.Reason = "missing mandatory evidence"
		if missingBuild {
			res.Reason = "production or candidate build unverified"
		} else if res.BaselineReceived < res.Cases {
			res.Reason = "incomplete production scan"
		}
	default:
		res.Verdict = "PASSED"
		res.Reason = "required checks satisfied"
		if candidate.Closed != nil {
			res.Reason = "closed staging passed, repeat the check on the live site"
		}
	}
	return res
}
func (r Result) Summary() string {
	var b strings.Builder
	if r.Inventory > r.Cases {
		fmt.Fprintf(&b, "Selected %d of %d inventory URLs\n", r.Cases, r.Inventory)
	}
	fmt.Fprintf(&b, "SEO RELEASE GUARD  ·  %s  ·  %s\n%s\n%d/%d responses  |  %d blockers  |  %d unknown  |  %d fixed  |  %d warnings\n", r.Profile, r.Verdict, r.Brief("en").String(), r.Received, r.Cases, r.Blockers, r.Unknown, r.Fixed, r.Warnings)
	fmt.Fprintf(&b, "Production %d/%d responses  |  build verified: production %t, candidate %t\n", r.BaselineReceived, r.Cases, r.BaselineVerified, r.CandidateVerified)
	for _, note := range r.Notes {
		fmt.Fprintf(&b, "  %s\n", note)
	}
	n := 0
	for _, row := range r.Rows {
		if row.Decision == "block" || row.Decision == "unknown" {
			fmt.Fprintf(&b, "\n%s  %s  %s\n  expected  %s\n  observed  %s\n", strings.ToUpper(row.Decision), row.Rule, row.URL, row.Expected, row.Actual)
			if row.Change == "no baseline" {
				fmt.Fprintf(&b, "  production  %s\n", row.Before)
			}
			n++
			if n == 10 {
				break
			}
		}
	}
	return b.String()
}
