package guard

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
)

type uiInput struct {
	Origin, Build, Header string
	Cases                 []Case
}

// The optional, operator-supplied browser adapter is trusted code, never read
// from YAML or the site. It receives no HTTP authorization or CI credentials.
func (p *Plan) browser(ctx context.Context, s *Snapshot, o Options) {
	input := uiInput{Origin: s.Origin, Header: p.Policy.BuildHeader, Build: s.Build}
	seen := map[string]bool{}
	for _, r := range p.Policy.Rules {
		if r.Check != "variant_ui" {
			continue
		}
		for _, id := range p.Matches[r.ID] {
			f := s.Pages[id]
			if seen[id] || !f.HTML || f.Problem != "" {
				continue
			}
			seen[id] = true
			input.Cases = append(input.Cases, p.ByID[id])
		}
	}
	if len(input.Cases) == 0 {
		return
	}
	raw, _ := json.Marshal(input)
	cmd := exec.CommandContext(ctx, "node", "--", o.BrowserScript)
	for _, v := range os.Environ() {
		k, _, _ := strings.Cut(v, "=")
		switch strings.ToUpper(k) {
		case "PATH", "SYSTEMROOT", "TEMP", "TMP", "TMPDIR", "HOME", "USERPROFILE", "LOCALAPPDATA", "NODE_PATH", "GUARD_CHROME", "PLAYWRIGHT_BROWSERS_PATH":
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Stdin = bytes.NewReader(raw)
	output, e := cmd.Output()
	if e != nil {
		return
	}
	result := map[string]string{}
	if json.Unmarshal(output, &result) != nil {
		return
	}
	for id := range seen {
		f := s.Pages[id]
		switch result[id] {
		case "wrong build":
			s.Fatal = "browser received a different build"
			return
		case "selected", "wrong SKU", "wrong price", "wrong currency", "wrong URL":
			f.UI = result[id]
		}
		s.Pages[id] = f
	}
}

// RequireBrowser promotes advisory UI assertions without relaxing any rule.
// A changed mode changes the snapshot identity.
func (p *Plan) RequireBrowser() bool {
	found := false
	for i, r := range p.Policy.Rules {
		if r.Check == "variant_ui" {
			found = true
			r.Mode = "require"
			r.Severity = "critical"
			r.OnUnknown = "stop"
			r.Threshold = nil
			p.Policy.Rules[i] = r
		}
	}
	p.Hash = ""
	b, _ := json.Marshal(p)
	p.Hash = digest(b)
	return found
}
