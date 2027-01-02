package guard

import (
	"regexp"
	"strings"
)

// Languages of the report. Saved JSON and the contract always use English.
var Languages = []string{"en", "uk"}

// word translates a fixed phrase. A phrase without a translation stays as is.
func word(lang, text string) string {
	if v, ok := ukrainian[text]; ok && lang == "uk" {
		return v
	}
	return text
}

var evidenceTail = regexp.MustCompile(`,? \[?evidence [0-9a-f]+\]`)

func withoutEvidence(s string) string { return evidenceTail.ReplaceAllString(s, "") }

// evidence translates a reported value. It can join several phrases, and some
// of them carry an address or a number.
func evidence(lang, text string) string {
	if lang != "uk" || text == "" {
		return text
	}
	parts := strings.Split(text, " · ")
	for i, part := range parts {
		parts[i] = phrase(part)
	}
	return strings.Join(parts, " · ")
}

func phrase(text string) string {
	if v, ok := ukrainian[text]; ok {
		return v
	}
	for _, v := range ukrainianPatterns {
		m := v.from.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		for i := range m[1:] {
			m[i+1] = phrase(m[i+1])
		}
		out := v.to
		for i, group := range m[1:] {
			out = strings.ReplaceAll(out, "$"+string(rune('1'+i)), group)
		}
		return out
	}
	return text
}

var references = []struct {
	from *regexp.Regexp
	to   string
}{
	{regexp.MustCompile(`\[unlisted [^\]]+\]`), "an address outside the list"},
	{regexp.MustCompile(`\[wrong origin [^\]]+\]`), "another site"},
	{regexp.MustCompile(`\[relative URL [^\]]+\]`), "an address without the domain"},
	{regexp.MustCompile(`\[invalid URL [^\]]+\]`), "an invalid address"},
	{regexp.MustCompile(`\[multiple Location headers[^\]]*\]`), "several addresses at once"},
}

// plain drops the hashes that bind evidence, since a reader needs the meaning.
func plain(lang, text string) string {
	for _, v := range references {
		text = v.from.ReplaceAllString(text, word(lang, v.to))
	}
	text = evidence(lang, withoutEvidence(text))
	if strings.HasSuffix(text, "→ /") {
		text += " (" + word(lang, "home page") + ")"
	}
	return text
}
