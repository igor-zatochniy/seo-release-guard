package guard

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Sample limits optional role/locale buckets. Explicit controls and graph
// dependencies are additive so sampling never hides a required target.
type Sample struct {
	Seed      string
	Pinned    []string
	PerLocale map[string]int `yaml:"per_locale"`
}

func (p *Plan) sample(cfg Sample, counts map[string]int) error {
	if !ident.MatchString(cfg.Seed) || len(cfg.PerLocale) == 0 {
		return fmt.Errorf("sampling needs a seed and per_locale limits")
	}
	for role, n := range cfg.PerLocale {
		if counts[role] == 0 || n < 1 {
			return fmt.Errorf("invalid sample limit for %s", role)
		}
	}
	type ranked struct{ id, rank string }
	buckets := map[string][]ranked{}
	p.SelectedBy = map[string]string{}
	var queue []string
	add := func(id, reason string) {
		if id != "" && p.SelectedBy[id] == "" {
			p.SelectedBy[id] = reason
			queue = append(queue, id)
		}
	}
	for _, id := range cfg.Pinned {
		if p.ByID[id].ID == "" {
			return fmt.Errorf("unknown pinned ID %s", id)
		}
		add(id, "pinned")
	}
	for _, c := range p.Cases {
		if cfg.PerLocale[c.Role] == 0 {
			add(c.ID, "inventory")
			continue
		}
		key := c.Role + "/" + c.Locale
		buckets[key] = append(buckets[key], ranked{c.ID, digest([]byte(cfg.Seed + "/" + c.ID))})
	}
	// The first edge to a dependency supplies its explanation. Keep both
	// the initial queue and the expansion of locale clusters deterministic.
	for _, key := range slices.Sorted(maps.Keys(buckets)) {
		bucket := buckets[key]
		slices.SortFunc(bucket, func(a, b ranked) int { return strings.Compare(a.rank, b.rank) })
		limit := cfg.PerLocale[p.ByID[bucket[0].id].Role]
		for _, x := range bucket[:min(limit, len(bucket))] {
			add(x.id, "sample")
		}
	}
	for i := 0; i < len(queue); i++ {
		c := p.ByID[queue[i]]
		add(c.Parent, "canonical target")
		add(c.Redirect, "redirect target")
		for _, path := range slices.Sorted(maps.Values(p.Groups[c.Group])) {
			add(p.ByPath[path].ID, "locale cluster")
		}
	}
	p.Cases = slices.DeleteFunc(p.Cases, func(c Case) bool { return p.SelectedBy[c.ID] == "" })
	return nil
}
