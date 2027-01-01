package guard

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/igor-zatochniy/seo-release-guard/internal/crawler"
	"github.com/igor-zatochniy/seo-release-guard/internal/robots"
	"golang.org/x/time/rate"
)

type Options struct {
	Workers, RPS, Retries        int
	Timeout                      time.Duration
	Local, AmbiguousHeaders      bool
	Closed                       bool // The operator keeps crawlers out of this preview on purpose.
	Authorization, BrowserScript string
}

func Defaults() Options { return Options{Workers: 4, RPS: 2, Retries: 1, Timeout: 10 * time.Second} }

type MapFacts struct {
	Listed                map[string]bool
	Complete, Unavailable bool
	Issue                 string
	Files, Entries        int
	SKUCount              int    `json:",omitempty"`
	SKUHash               string `json:",omitempty"`
}
type Snapshot struct {
	Schema                        int
	PlanHash, Origin, Build, Time string
	Verified                      bool
	Pages                         map[string]Facts
	Sitemap                       MapFacts
	Requests                      int64
	Fatal                         string
	Closed                        *Closure `json:",omitempty"`
}
type scanner struct {
	p             *Plan
	opts          Options
	origin, build string
	client        *http.Client
	limit         *rate.Limiter
	count         atomic.Int64
	confirmed     atomic.Int64
	wrongBuild    atomic.Bool
	cancel        context.CancelFunc
	found         func(source, path string) // Optional listener for sitemap pages.
}
type response struct {
	code    int
	h       http.Header
	data    []byte
	problem string
}

// newScanner validates operator input before any network access.
func (p *Plan) newScanner(origin, build string, o Options, cancel context.CancelFunc) (*scanner, error) {
	origin, e := Origin(origin)
	if e != nil {
		return nil, e
	}
	u, _ := url.Parse(origin)
	if o.Local {
		ip, e := netip.ParseAddr(u.Hostname())
		if e != nil || !ip.IsLoopback() {
			return nil, errors.New("local mode accepts literal loopback origins only")
		}
	}
	if o.Authorization != "" && u.Scheme != "https" && !o.Local {
		return nil, errors.New("authorization requires HTTPS")
	}
	if o.Workers < 1 || o.Workers > 32 || o.RPS < 1 || o.RPS > 500 || o.Retries < 0 || o.Retries > 3 || o.Timeout <= 0 || o.Timeout > time.Minute {
		return nil, errors.New("invalid workers (1..32), rps (1..500), retries (0..3) or timeout (0..1m)")
	}
	if p.Policy.BuildHeader != "" && !buildID.MatchString(build) || p.Policy.BuildHeader == "" && build != "" {
		return nil, errors.New("build ID and policy build_header must be specified together")
	}
	if o.Closed && origin == p.Policy.PublicOrigin {
		return nil, errors.New("a public site cannot be checked as closed staging")
	}
	if o.Closed && o.AmbiguousHeaders {
		return nil, errors.New("closed staging already covers site-wide noindex headers, drop ambiguous headers")
	}
	tr := crawler.NewHTTPTransport(crawler.TransportConfig{Workers: o.Workers, AllowPrivateTargets: o.Local}, o.Timeout)
	return &scanner{p: p, opts: o, origin: origin, build: build, limit: rate.NewLimiter(rate.Limit(o.RPS), 1), cancel: cancel,
		client: &http.Client{Transport: tr, Timeout: o.Timeout, CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// robots returns nil policies when the file cannot be read reliably.
func (s *scanner) robots(ctx context.Context) (google, agent *robots.Policy, rb response) {
	rb = s.fetch(ctx, "/robots.txt", robots.MaxPolicyBytes)
	if rb.problem == "" && (rb.code == 200 || rb.code == 404 || rb.code == 410) {
		body := ""
		if rb.code == 200 {
			body = string(rb.data)
		}
		if !strings.Contains(strings.ToLower(body), "<html") {
			google, _ = robots.CompilePolicyContext(ctx, body, "Googlebot")
			agent, _ = robots.CompilePolicyContext(ctx, body, "SEOReleaseGuard")
		}
	}
	return google, agent, rb
}

// facts reads one response as a page of this plan's public origin.
func (p *Plan) facts(c Case, r response, origin string, ambiguous bool) Facts {
	f := Facts{Status: r.code, Problem: r.problem}
	if r.problem != "" {
		return f
	}
	if r.code >= 300 && r.code < 400 {
		base, _ := url.Parse(p.Policy.PublicOrigin + c.Path)
		if locations := r.h.Values("Location"); len(locations) > 1 {
			// Location is a single destination. Keep the order and
			// multiplicity without persisting any raw header values.
			key := digest([]byte(strings.Join(locations, "\x00")))
			f.Location = fmt.Sprintf("[multiple Location headers: %d, evidence %s]", len(locations), key[:24])
		} else {
			f.Location = p.ref(base, r.h.Get("Location"), false)
		}
	} else if r.code == 200 {
		p.extract(&f, c, r.h, r.data, origin, ambiguous)
	}
	return f
}

func (p *Plan) Scan(ctx context.Context, origin, build string, o Options) (Snapshot, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	sc, e := p.newScanner(origin, build, o, cancel)
	if e != nil {
		return Snapshot{}, e
	}
	defer sc.client.CloseIdleConnections()
	origin = sc.origin
	s := Snapshot{Schema: 1, PlanHash: p.Hash, Origin: origin, Build: build, Time: time.Now().UTC().Format(time.RFC3339), Pages: map[string]Facts{}}
	google, agent, _ := sc.robots(ctx)
	out := make([]Facts, len(p.Cases))
	var preview *previewView
	if o.Closed {
		// The operator owns this preview and asked for the check, so its
		// robots.txt is evidence here and not an instruction to leave.
		agent, _ = robots.CompilePolicyContext(ctx, "", "SEOReleaseGuard")
		preview = p.previewView(origin)
	}
	var next atomic.Int64
	var wg sync.WaitGroup
	for range min(o.Workers, len(out)) {
		wg.Go(func() {
			for {
				i := int(next.Add(1) - 1)
				if i >= len(out) {
					return
				}
				c := p.Cases[i]
				u, _ := url.Parse(c.Path)
				access := ""
				if google != nil {
					if ok, err := google.AllowsURLContext(ctx, u); err == nil {
						access = "deny"
						if ok {
							access = "allow"
						}
					}
				}
				if !allowed(ctx, agent, u) {
					out[i] = Facts{Robots: access, Problem: "robots policy unavailable or disallows collector"}
					continue
				}
				r := sc.fetch(ctx, c.Path, 4<<20)
				out[i] = p.facts(c, r, origin, o.AmbiguousHeaders)
				out[i].Robots = access
				if preview != nil {
					preview.pages[i] = preview.plan.facts(c, r, origin, false)
					preview.pages[i].Robots = access
				}
			}
		})
	}
	wg.Wait()
	if preview != nil {
		root := &url.URL{Path: "/"}
		blanket := google != nil && !allowed(ctx, google, root)
		if s.Closed = preview.closure(out, blanket); s.Closed != nil && s.Closed.Host {
			out, sc.p = preview.pages, preview.plan
		}
	}
	for i, c := range p.Cases {
		s.Pages[c.ID] = out[i]
	}
	if len(p.Policy.Sitemaps) > 0 {
		s.Sitemap = sc.maps(ctx, agent)
	}
	if sc.wrongBuild.Load() {
		s.Fatal = "deployment header missing, mixed or different from expected build"
	}
	s.Requests = sc.count.Load()
	if build != "" && s.Fatal == "" && sc.confirmed.Load() > 0 {
		s.Verified = true
	}
	if s.Fatal == "" && o.BrowserScript != "" {
		p.browser(ctx, &s, o)
	}
	return s, nil
}
func allowed(ctx context.Context, pol *robots.Policy, u *url.URL) bool {
	if pol == nil {
		return false
	}
	yes, err := pol.AllowsURLContext(ctx, u)
	return err == nil && yes
}
func (s *scanner) fetch(ctx context.Context, path string, size int64) response {
	for attempt := 0; ; attempt++ {
		if err := s.limit.Wait(ctx); err != nil {
			return response{problem: "time budget exhausted"}
		}
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, s.origin+path, nil)
		if e != nil {
			return response{problem: "invalid request"}
		}
		req.Header.Set("User-Agent", "SEOReleaseGuard/1.0")
		if s.opts.Authorization != "" {
			req.Header.Set("Authorization", s.opts.Authorization)
		}
		s.count.Add(1)
		resp, err := s.client.Do(req)
		var r response
		wait := time.Duration(attempt+1) * 200 * time.Millisecond
		if err != nil {
			r.problem = "network error or timeout"
		} else {
			r.h = resp.Header
			r.code = resp.StatusCode
			if r.code == 429 || r.code == 401 || r.code == 403 || r.code == 407 {
				r.problem = "access or rate limit"
			}
			if h := s.p.Policy.BuildHeader; h != "" && r.problem == "" {
				values := r.h.Values(h)
				if len(values) != 1 || values[0] != s.build {
					s.wrongBuild.Store(true)
					s.cancel()
					resp.Body.Close()
					return response{problem: "wrong build"}
				}
				s.confirmed.Add(1)
			}
			if r.code == 200 {
				r.data, err = boundedRead(resp.Body, size)
				if err != nil {
					r.problem = "incomplete response or size limit"
				}
			}
			resp.Body.Close()
			if after := r.h.Get("Retry-After"); after != "" {
				if n, e := strconv.Atoi(after); e == nil && n >= 0 {
					if n > 30 {
						return r
					}
					wait = time.Duration(n) * time.Second
				} else if t, e := http.ParseTime(after); e == nil {
					wait = time.Until(t)
				}
			}
		}
		if attempt >= s.opts.Retries || r.code != 429 && r.code < 500 && err == nil || wait > s.opts.Timeout {
			return r
		}
		select {
		case <-ctx.Done():
			return response{problem: "time budget exhausted"}
		case <-time.After(wait):
		}
	}
}

// Unicode spaces outside XML's four whitespace characters are data.
const xmlWhitespace = " \t\r\n"

// DecodeElement into a string silently ignores nested elements. A loc must
// contain a single text value, including escaped characters or CDATA.
func readLocation(d *xml.Decoder) (string, error) {
	var text strings.Builder
	for {
		token, err := d.Token()
		if err != nil {
			return "", err
		}
		switch v := token.(type) {
		case xml.CharData:
			if text.Len()+len(v) > 8192 {
				return "", errors.New("loc too long")
			}
			text.Write(v)
		case xml.EndElement:
			return strings.Trim(text.String(), xmlWhitespace), nil
		case xml.Comment, xml.ProcInst:
			continue
		default:
			return "", errors.New("non-text content in loc")
		}
	}
}

const sitemapNS = "http://www.sitemaps.org/schemas/sitemap/0.9"

// Keep paths and queries intact. Only the authority is normalized, using
// the same rules as canonical and alternate links, before any child fetch.
func sitemapURL(raw, origin string) (*url.URL, bool) {
	if strings.ContainsAny(raw, "#\\ \t\r\n") {
		return nil, false
	}
	u, err := url.Parse(wireURL(raw))
	if err != nil || u.User != nil || u.Host == "" || !validPath(u.RequestURI()) {
		return nil, false
	}
	host, err := crawler.NormalizeAuthority(u)
	return u, err == nil && u.Scheme+"://"+host == origin
}

// Only child sitemap paths on the declared public origin may be requested.
// A listed page is never fetched unless it was selected independently in the plan.
func (s *scanner) maps(ctx context.Context, agent *robots.Policy) (m MapFacts) {
	m = MapFacts{Listed: map[string]bool{}, Complete: true}
	// Keep at most one file's SKU digests in memory. Include the source map
	// and multiplicity, but ignore ordering within and between sitemap files.
	var files, entriesWithSKU, issues []string
	var source, firstIssue string
	flush := func() {
		// A second empty or malformed file must not disappear behind a
		// previous error with the same label. Keep file paths private.
		if m.Issue != "" {
			issues = append(issues, digest([]byte(source+"\x00"+m.Issue)))
			if firstIssue == "" || m.Issue < firstIssue {
				firstIssue = m.Issue
			}
			m.Issue = ""
		}
		if len(entriesWithSKU) != 0 {
			files = append(files, digest([]byte(source+"\x00"+evidenceSet(entriesWithSKU))))
			entriesWithSKU = nil
		}
	}
	defer func() {
		flush()
		if len(issues) != 0 {
			m.Issue = fmt.Sprintf("%s [evidence %s]", firstIssue, evidenceSet(issues))
		}
		m.SKUHash = evidenceSet(files)
	}()
	todo := append([]string{}, s.p.Policy.Sitemaps...)
	seen := map[string]bool{}
	remaining := int64(100 << 20)
	for len(todo) > 0 {
		flush()
		path := todo[0]
		source = path
		todo = todo[1:]
		if seen[path] || m.Files >= 64 || remaining < 1 || ctx.Err() != nil {
			m.Complete = false
			break
		}
		seen[path] = true
		m.Files++
		u, _ := url.Parse(path)
		if !allowed(ctx, agent, u) {
			m.Complete = false
			m.Unavailable = true
			continue
		}
		r := s.fetch(ctx, path, min(remaining, 50<<20))
		if r.problem != "" {
			m.Complete = false
			m.Unavailable = true
			continue
		}
		if r.code != 200 {
			m.Unavailable = m.Unavailable || unavailableStatus(r.code)
			m.Issue = fmt.Sprintf("sitemap HTTP %d", r.code)
			m.Complete = false
			continue
		}
		var reader io.Reader = bytes.NewReader(r.data)
		if bytes.HasPrefix(r.data, []byte{0x1f, 0x8b}) {
			gz, e := gzip.NewReader(reader)
			if e != nil {
				m.Complete = false
				m.Issue = "invalid gzip"
				continue
			}
			reader = gz
		}
		lr := &io.LimitedReader{R: reader, N: min(remaining, 50<<20) + 1}
		initial := lr.N
		d := xml.NewDecoder(withoutBOM(lr))
		depth := 0
		root := ""
		entries := 0
		var location *url.URL
		var extension bool
		for {
			token, e := d.Token()
			if lr.N <= 0 || ctx.Err() != nil {
				m.Complete = false
				break
			}
			if e == io.EOF {
				if root == "" {
					// EOF after whitespace, a declaration or comments alone
					// cannot establish that a URL is absent from the map.
					m.Complete = false
					m.Issue = "missing sitemap root"
				} else if entries == 0 {
					m.Issue = "empty sitemap"
				}
				break
			}
			if e != nil {
				m.Issue = "invalid XML"
				m.Complete = false
				break
			}
			switch v := token.(type) {
			case xml.StartElement:
				if depth == 0 {
					if root != "" || v.Name.Space != sitemapNS || v.Name.Local != "sitemapindex" && v.Name.Local != "urlset" {
						m.Issue = "invalid sitemap root"
						m.Complete = false
						return m
					}
					root = v.Name.Local
				}
				if depth == 1 {
					location = nil
					if v.Name.Space != sitemapNS || root == "urlset" && v.Name.Local != "url" || root == "sitemapindex" && v.Name.Local != "sitemap" {
						m.Issue = "invalid sitemap entry"
						m.Complete = false
						return m
					}
				}
				if depth >= 32 {
					m.Complete = false
					return m
				}
				if depth == 2 {
					extension = v.Name.Space != "" && v.Name.Space != sitemapNS
					if !extension && (v.Name.Space != sitemapNS || !sitemapField(root, v.Name.Local)) {
						m.Issue = "invalid sitemap field"
						m.Complete = false
						return m
					}
				}
				if depth == 3 && !extension {
					m.Issue = "nested sitemap field"
					m.Complete = false
					return m
				}
				if depth == 2 && !extension && v.Name.Local == "loc" {
					if location != nil {
						m.Issue = "duplicate loc"
						m.Complete = false
						return m
					}
					raw, err := readLocation(d)
					if err != nil {
						m.Complete = false
						if lr.N > 0 {
							m.Issue = "invalid loc XML"
						}
						return m
					}
					ref, ok := sitemapURL(raw, s.p.Policy.PublicOrigin)
					if !ok {
						m.Issue = "invalid or non-public loc"
						m.Complete = false
						return m
					}
					location = ref
					continue
				}
				depth++
			case xml.EndElement:
				// Only commit membership or queue a child after the complete
				// entry has been validated. A duplicate loc invalidates both.
				if depth == 2 {
					if location == nil {
						m.Issue = "missing loc"
						m.Complete = false
						return m
					}
					entries++
					if entries > 50000 {
						m.Issue = "too many sitemap entries"
						m.Complete = false
						return m
					}
					path := location.RequestURI()
					if root == "sitemapindex" {
						if len(todo) >= 64 {
							m.Complete = false
							return m
						}
						todo = append(todo, path)
					} else {
						m.Entries++
						if s.found != nil {
							s.found(source, path)
						}
						if c, ok := s.p.ByPath[path]; ok {
							m.Listed[c.ID] = true
						}
						if location.Query().Has("sku") {
							m.SKUCount++
							entriesWithSKU = append(entriesWithSKU, digest([]byte(path)))
						}
					}
				}
				depth--
			case xml.CharData:
				// Only scalar fields and extension elements can contain text.
				if depth <= 2 && len(bytes.Trim(v, xmlWhitespace)) > 0 {
					m.Issue = "unexpected sitemap text"
					m.Complete = false
					return m
				}
			}
		}
		remaining -= initial - lr.N
	}
	return m
}

func sitemapField(root, name string) bool {
	switch name {
	case "loc", "lastmod":
		return true
	case "changefreq", "priority":
		return root == "urlset"
	}
	return false
}
