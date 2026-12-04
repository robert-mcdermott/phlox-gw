package phloxgw

import (
	"io/fs"
	"regexp"
	"testing"
)

// TestEmbeddedDashboardHasEveryReferencedAsset guards against adding a script
// or stylesheet to index.html without adding it to the frontend build.
func TestEmbeddedDashboardHasEveryReferencedAsset(t *testing.T) {
	index, err := fs.ReadFile(Frontend, "frontend/dist/index.html")
	if err != nil {
		t.Fatalf("read index.html: %v", err)
	}
	refs := regexp.MustCompile(`(?:src|href)="/([^"]+)"`).FindAllSubmatch(index, -1)
	if len(refs) < 4 {
		t.Fatalf("found only %d asset references in index.html", len(refs))
	}
	seen := map[string]bool{}
	for _, ref := range refs {
		name := string(ref[1])
		seen[name] = true
		info, err := fs.Stat(Frontend, "frontend/dist/"+name)
		if err != nil {
			t.Errorf("index.html references /%s, which is not embedded: %v", name, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("embedded asset /%s is empty", name)
		}
	}
	for _, name := range []string{"app.js", "connect.js", "styles.css"} {
		if !seen[name] {
			t.Errorf("index.html does not reference /%s", name)
		}
	}
}
