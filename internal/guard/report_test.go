package guard

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestReportOrderAndEscaping(t *testing.T) {
	dir := t.TempDir()
	r := Result{
		Code: 1, Verdict: "BLOCKED", Profile: "test",
		Rows: []Row{
			{Case: "unchanged-url", Decision: "pass", Change: "stable"},
			{Case: "repaired-url", Decision: "pass", Change: "fixed"},
			{Case: "first-url", Decision: "block", Change: "existing"},
			{Case: "second-url", Decision: "block", Change: "regression"},
			{Case: "missing-url", Decision: "unknown", Change: "unverified"},
		},
	}
	const unsafeValue = "</script><script>document.write(1)</script>"
	r.Build, r.Reason, r.Rows[0].Evidence = unsafeValue, unsafeValue, unsafeValue
	original := append([]Row(nil), r.Rows...)
	if err := r.Write(dir, "en"); err != nil {
		t.Fatal(err)
	}
	html, err := os.ReadFile(filepath.Join(dir, "report.html"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(html, []byte(unsafeValue)) || !bytes.Contains(html, []byte("data:font/woff2;base64,")) {
		t.Fatal("expected escaped scan input and an embedded font")
	}
	prev := -1
	for _, id := range []string{"first-url", "second-url", "missing-url", "repaired-url", "unchanged-url"} {
		pos := bytes.Index(html, []byte(id))
		if pos <= prev {
			t.Fatalf("missing or out-of-order HTML result %q", id)
		}
		prev = pos
	}
	var saved Result
	if err := ReadJSON(filepath.Join(dir, "result.json"), &saved); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(r.Rows, original) || !reflect.DeepEqual(saved.Rows, original) {
		t.Fatal("report rendering changed the input or JSON evidence")
	}
}
