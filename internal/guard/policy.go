// Package guard collects reproducible SEO observations and evaluates release policies.
package guard

import (
	"bytes"
	"crypto/sha256"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/igor-zatochniy/seo-release-guard/internal/crawler"
	"github.com/igor-zatochniy/seo-release-guard/internal/international"
	"go.yaml.in/yaml/v3"
)

const Version = "1.0.7-dev"
const Day = "2006-01-02"

var ident = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,99}$`)
var buildID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:@-]{0,150}$`)
var money = regexp.MustCompile(`^[0-9]+(\.[0-9]{1,4})?$`)
var headerName = regexp.MustCompile(`^[A-Za-z][a-zA-Z0-9-]{0,63}$`)

type Policy struct {
	Version            int
	Profile, Inventory string
	PublicOrigin       string         `yaml:"public_origin"`
	BuildHeader        string         `yaml:"build_header"`
	RequiredCases      int            `yaml:"required_cases"`
	RequiredGroups     map[string]int `yaml:"required_groups"`
	Sampling           *Sample
	Sitemaps           []string
	Rules              []Rule
	Exceptions         []Exception
}
type Rule struct {
	ID, Check, Mode, Severity, Expect string
	Roles                             []string
	PathPrefix                        string   `yaml:"path_prefix"`
	QueryHas                          []string `yaml:"query_has"`
	MinMatches                        int      `yaml:"min_matches"`
	OnUnknown                         string   `yaml:"on_unknown"`
	Threshold                         *Threshold
}
type Threshold struct {
	Count, Percent int
	Operator       string
}
type Exception struct{ Rule, Case, Reason, Owner, Ticket, Until, Actual string }
type Case struct {
	ID, Role, Path                                                         string
	Status                                                                 int
	Parent, Redirect, Locale, Group, Product, SKU, Price, Currency, Marker string
}
type Plan struct {
	Policy        Policy
	InventoryHash string
	SelectedBy    map[string]string `json:"-"` // Display only, never part of snapshot identity.
	Cases         []Case
	Hash          string
	ByID, ByPath  map[string]Case              `json:"-"`
	Groups        map[string]map[string]string `json:"-"`
	Matches       map[string][]string
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

// Older snapshots can lose URL characters, contradictory product links
// and build changes during browser navigation. Recollect both sides.
func (p *Plan) refreshHash() {
	p.Hash = ""
	data, _ := json.Marshal(p)
	p.Hash = digest(append([]byte("guard-evidence-v8\n"), data...))
}
func boundedRead(r io.Reader, size int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, size+1))
	if int64(len(b)) > size {
		return nil, errors.New("size limit exceeded")
	}
	return b, err
}
func readFile(file string, size int64) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return boundedRead(f, size)
}

func Load(file string) (*Plan, error) {
	raw, err := readFile(file, 1<<20)
	if err != nil {
		return nil, err
	}
	var p Policy
	if err = decode(raw, &p); err != nil {
		return nil, err
	}
	if !filepath.IsLocal(p.Inventory) {
		return nil, errors.New("inventory must be a relative local path")
	}
	base, err := os.OpenRoot(filepath.Dir(file))
	if err != nil {
		return nil, err
	}
	defer base.Close()
	f, err := base.Open(p.Inventory)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	inv, err := boundedRead(f, 32<<20)
	if err != nil {
		return nil, err
	}
	return compile(p, inv)
}
func Parse(raw, inv []byte) (*Plan, error) {
	var p Policy
	if err := decode(raw, &p); err != nil {
		return nil, err
	}
	return compile(p, inv)
}
func decode(raw []byte, p *Policy) error {
	d := yaml.NewDecoder(bytes.NewReader(raw))
	d.KnownFields(true)
	if err := d.Decode(p); err != nil {
		return fmt.Errorf("policy: %w", err)
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return errors.New("expected one YAML document")
	}
	return nil
}
func Origin(s string) (string, error) {
	u, e := url.Parse(s)
	if e != nil || u.User != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" ||
		(u.Path != "" && u.Path != "/") || strings.ContainsAny(s, "?#\\") || u.Opaque != "" {
		return "", errors.New("expected an HTTP(S) origin without path, credentials or query")
	}
	host, e := crawler.NormalizeAuthority(u)
	if e != nil {
		return "", e
	}
	return u.Scheme + "://" + host, nil
}

// Escape non-ASCII bytes and unsafe path punctuation before parsing.
// Otherwise net/url can drop RawPath and decode an escaped separator
// when it has to escape another character in the same path.
// Normalize the hex case of path escapes without decoding delimiters.
// Preserve query order and original query escapes.
func wireURL(s string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	inPath := true
	start := 0
	for i := 0; i < len(s); i++ {
		switch {
		case s[i] == '?' || s[i] == '#':
			inPath = false
		case inPath && s[i] == '%' && i+2 < len(s):
			for j := i + 1; j <= i+2; j++ {
				if s[j] >= 'a' && s[j] <= 'f' {
					b.WriteString(s[start:j])
					b.WriteByte(s[j] - 'a' + 'A')
					start = j + 1
				}
			}
			i += 2
		case s[i] >= 0x80 || inPath && strings.IndexByte("\"<>^`{|}", s[i]) >= 0:
			b.WriteString(s[start:i])
			b.WriteByte('%')
			b.WriteByte(hex[s[i]>>4])
			b.WriteByte(hex[s[i]&15])
			start = i + 1
		}
	}
	if start == 0 {
		return s
	}
	b.WriteString(s[start:])
	return b.String()
}

func validPath(s string) bool {
	if !strings.HasPrefix(s, "/") || strings.HasPrefix(s, "//") || strings.ContainsAny(s, "#\\ \n\r\t") || len(s) > 4096 {
		return false
	}
	u, e := url.ParseRequestURI(s)
	if e != nil || u.Host != "" || u.IsAbs() || u.ForceQuery || strings.ContainsAny(u.Path, "\x00\r\n\\") {
		return false
	}
	for _, v := range strings.Split(u.Path, "/") {
		if v == "." || v == ".." {
			return false
		}
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return false
	}
	for k, v := range q {
		if !ident.MatchString(k) || len(v) != 1 || v[0] == "" || strings.ContainsAny(v[0], "\x00\r\n") {
			return false
		}
	}
	return true
}
func (r Rule) applies(c Case) bool {
	if len(r.Roles) > 0 && !slices.Contains(r.Roles, c.Role) || !strings.HasPrefix(c.Path, r.PathPrefix) {
		return false
	}
	if len(r.QueryHas) == 0 {
		return true
	}
	u, _ := url.Parse(c.Path)
	for _, k := range r.QueryHas {
		if !u.Query().Has(k) {
			return false
		}
	}
	return true
}

const CSVHeader = "id,role,path,status,parent,redirect,locale,group,product,sku,price,currency,marker"

func compile(p Policy, inv []byte) (*Plan, error) {
	if p.Version != 1 || !ident.MatchString(p.Profile) || !filepath.IsLocal(p.Inventory) || p.RequiredCases < 1 || p.RequiredCases > 100000 || len(p.Rules) < 1 || len(p.Rules) > 128 || len(p.Sitemaps) > 64 {
		return nil, errors.New("invalid policy version, profile, inventory, required_cases (1..100000), sitemaps or rule count (1..128)")
	}
	var err error
	if p.PublicOrigin, err = Origin(p.PublicOrigin); err != nil {
		return nil, err
	}
	if p.BuildHeader != "" && !headerName.MatchString(p.BuildHeader) {
		return nil, errors.New("invalid build_header")
	}
	sitemaps := make(map[string]bool)
	for i, v := range p.Sitemaps {
		v = wireURL(v)
		if !validPath(v) || sitemaps[v] {
			return nil, errors.New("invalid or duplicate sitemap path")
		}
		sitemaps[v] = true
		p.Sitemaps[i] = v
	}
	plan := &Plan{ByID: map[string]Case{}, ByPath: map[string]Case{}, Groups: map[string]map[string]string{}, Matches: map[string][]string{}}
	r := csv.NewReader(bytes.NewReader(inv))
	header, e := r.Read()
	if e != nil || !slices.Equal(header, strings.Split(CSVHeader, ",")) {
		return nil, fmt.Errorf("expected CSV header %s", CSVHeader)
	}
	counts := map[string]int{}
	for i := 2; ; i++ {
		fields, e := r.Read()
		if e == io.EOF {
			break
		}
		if e != nil {
			return nil, e
		}
		if i > p.RequiredCases+1 {
			return nil, errors.New("more cases than required_cases")
		}
		for _, v := range fields {
			if strings.TrimSpace(v) != v || len(v) > 4096 || strings.ContainsAny(v, "\r\n\x00") {
				return nil, fmt.Errorf("invalid inventory value, row %d", i)
			}
		}
		code, _ := strconv.Atoi(fields[3])
		fields[2] = wireURL(fields[2])
		c := Case{fields[0], fields[1], fields[2], code, fields[4], fields[5], strings.ToLower(fields[6]), fields[7], fields[8], fields[9], fields[10], fields[11], fields[12]}
		redirect := slices.Contains([]int{301, 302, 303, 307, 308}, code)
		if !ident.MatchString(c.ID) || !ident.MatchString(c.Role) || !validPath(c.Path) || plan.ByID[c.ID].ID != "" || plan.ByPath[c.Path].ID != "" ||
			(!redirect && !slices.Contains([]int{200, 404, 410}, code)) || redirect != (c.Redirect != "") || c.Status != 200 && c.Parent != "" {
			return nil, fmt.Errorf("invalid or duplicate case, URL, status or redirect, row %d", i)
		}
		if c.SKU != "" {
			u, _ := url.Parse(c.Path)
			if !ident.MatchString(c.SKU) || u.Query().Get("sku") != c.SKU {
				return nil, fmt.Errorf("%s: sku must match one query value", c.ID)
			}
		}
		if c.Locale != "" && !international.ValidLanguage(c.Locale) {
			return nil, fmt.Errorf("%s: invalid locale", c.ID)
		}
		if c.Group != "" {
			if plan.Groups[c.Group] == nil {
				plan.Groups[c.Group] = map[string]string{}
			}
			if c.Status != 200 || c.Locale == "" || plan.Groups[c.Group][c.Locale] != "" {
				return nil, fmt.Errorf("%s: ambiguous locale group", c.ID)
			}
			plan.Groups[c.Group][c.Locale] = c.Path
		}
		counts[c.Role]++
		plan.Cases = append(plan.Cases, c)
		plan.ByID[c.ID] = c
		plan.ByPath[c.Path] = c
	}
	if len(plan.Cases) != p.RequiredCases {
		return nil, fmt.Errorf("expected %d cases, got %d", p.RequiredCases, len(plan.Cases))
	}
	for k, n := range p.RequiredGroups {
		if n < 1 || counts[k] != n {
			return nil, fmt.Errorf("required group %s: expected %d, got %d", k, n, counts[k])
		}
	}
	for _, c := range plan.Cases {
		if c.Parent != "" {
			parent := plan.ByID[c.Parent]
			if parent.Status != 200 || parent.Parent != "" || parent.Locale != c.Locale || parent.Product != c.Product || parent.Product == "" {
				return nil, fmt.Errorf("%s: invalid parent, product or locale", c.ID)
			}
		}
		if c.Redirect != "" && plan.ByID[c.Redirect].Status != 200 {
			return nil, fmt.Errorf("%s: redirect needs a listed, direct HTTP 200 target", c.ID)
		}
	}
	plan.InventoryHash = digest(bytes.ReplaceAll(inv, []byte("\r\n"), []byte("\n")))
	if p.Sampling != nil {
		if err = plan.sample(*p.Sampling, counts); err != nil {
			return nil, err
		}
	}
	if err = plan.compileRules(&p, counts); err != nil {
		return nil, err
	}
	plan.Policy = p
	plan.refreshHash()
	return plan, nil
}

func (p *Plan) RulesByCase() map[string][]string {
	out := make(map[string][]string, len(p.Cases))
	for _, r := range p.Policy.Rules {
		for _, id := range p.Matches[r.ID] {
			out[id] = append(out[id], r.ID)
		}
	}
	return out
}

var checks = map[string][]string{
	"http": {""}, "canonical": {"self", "parent"}, "robots": {"allow", "deny"}, "indexing": {"open", "noindex"},
	"links": {"no_sku"}, "sitemap": {"present", "absent", "clean"}, "hreflang": {"cluster"},
	"product": {"main"}, "variant_ui": {"selected"}, "marker": {"present"},
}

func (plan *Plan) compileRules(p *Policy, counts map[string]int) error {
	keys := map[string]string{}
	obligations := 0
	covered := map[string]bool{}
	for i := range p.Rules {
		r := &p.Rules[i]
		r.PathPrefix = wireURL(r.PathPrefix)
		if r.Mode == "" {
			r.Mode = "require"
		}
		if r.Severity == "" {
			r.Severity = "critical"
		}
		if r.OnUnknown == "" {
			r.OnUnknown = "stop"
			if r.Mode == "observe" || r.Severity == "warning" {
				r.OnUnknown = "report"
			}
		}
		_, exists := plan.Matches[r.ID]
		if r.Mode == "observe" && r.OnUnknown == "stop" {
			return fmt.Errorf("%s: observe cannot stop on unknown evidence, use severity warning with require or no_regression", r.ID)
		}
		if exists || !ident.MatchString(r.ID) || !slices.Contains(checks[r.Check], r.Expect) ||
			!slices.Contains([]string{"require", "no_regression", "observe"}, r.Mode) ||
			!slices.Contains([]string{"critical", "warning"}, r.Severity) || !slices.Contains([]string{"stop", "report"}, r.OnUnknown) ||
			r.Severity == "critical" && r.Mode != "observe" && r.OnUnknown != "stop" ||
			r.MinMatches < 0 || r.PathPrefix != "" && !validPath(r.PathPrefix) ||
			r.Check == "sitemap" && len(p.Sitemaps) == 0 {
			return fmt.Errorf("invalid rule %q, selector, expectation or duplicate ID", r.ID)
		}
		if t := r.Threshold; t != nil && (t.Count < 1 || t.Percent < 1 || t.Percent > 100 || t.Operator != "and" && t.Operator != "or") {
			return fmt.Errorf("%s: invalid threshold", r.ID)
		}
		for _, role := range r.Roles {
			if counts[role] == 0 {
				return fmt.Errorf("%s: unknown role %s", r.ID, role)
			}
		}
		for _, c := range plan.Cases {
			if !r.applies(c) {
				continue
			}
			key := c.ID + "/" + r.Check
			if r.Check == "sitemap" && r.Expect == "clean" {
				key += "/global"
			}
			if prev, ok := keys[key]; ok && prev != r.Expect {
				return fmt.Errorf("%s: conflicting expectations for %s", r.ID, c.ID)
			}
			keys[key] = r.Expect
			if r.Check == "http" && r.Mode == "require" && r.Severity == "critical" && r.Threshold == nil {
				covered[c.ID] = true
			}
			if c.Status != 200 && r.Check != "http" && r.Check != "sitemap" && r.Check != "robots" ||
				r.Check == "canonical" && (r.Expect == "parent") != (c.Parent != "") ||
				r.Check == "hreflang" && len(plan.Groups[c.Group]) < 2 || r.Check == "product" && c.Product == "" ||
				r.Check == "marker" && c.Marker == "" || r.Check == "variant_ui" && (c.SKU == "" || !money.MatchString(c.Price) || len(c.Currency) != 3) {
				return fmt.Errorf("%s: missing or conflicting contract for %s", r.ID, c.ID)
			}
			plan.Matches[r.ID] = append(plan.Matches[r.ID], c.ID)
			obligations++
			if obligations > 1000000 {
				return errors.New("more than 1M checks")
			}
		}
		matched := len(plan.Matches[r.ID])
		if matched < max(1, r.MinMatches) {
			return fmt.Errorf("%s: insufficient matching cases", r.ID)
		}
		// Under OR the percentage can still trigger on a smaller sample.
		if t := r.Threshold; t != nil && t.Operator == "and" && t.Count > matched && r.Severity == "critical" && r.Mode != "observe" {
			return fmt.Errorf("%s: threshold count %d exceeds %d matched cases", r.ID, t.Count, matched)
		}
	}
	for _, c := range plan.Cases {
		if !covered[c.ID] {
			return fmt.Errorf("%s: missing required critical http rule", c.ID)
		}
		if c.Marker != "" && keys[c.ID+"/marker"] == "" {
			return fmt.Errorf("%s: marker column requires a marker rule", c.ID)
		}
		if c.Parent != "" && keys[c.ID+"/canonical"] == "parent" {
			for check, expect := range map[string]string{"canonical": "self", "robots": "allow", "indexing": "open"} {
				if keys[c.Parent+"/"+check] != expect {
					return fmt.Errorf("%s: parent requires %s=%s", c.ID, check, expect)
				}
			}
		}
	}
	for _, x := range p.Exceptions {
		_, err := time.Parse(Day, x.Until)
		if err != nil || strings.TrimSpace(x.Reason) == "" || strings.TrimSpace(x.Ticket) == "" ||
			strings.TrimSpace(x.Owner) == "" || strings.TrimSpace(x.Actual) == "" || !slices.Contains(plan.Matches[x.Rule], x.Case) {
			return errors.New("exception requires matched rule + case, actual, owner, ticket, reason and YYYY-MM-DD expiry")
		}
	}
	return nil
}
