//go:build !wasip1

package persist_test

import (
	"strings"
	"testing"

	"github.com/Cyenoch/mygostack/db/persist"
)

func TestOpenAppRejectsUnsafeNames(t *testing.T) {
	for _, name := range []string{"", " \t", ".", "..", "a..b", "a/b", `a\b`, "C:foo", "a\x00b", "a\nb", "trailing.", "NUL.json", "COM1", strings.Repeat("a", 129)} {
		if s, err := persist.OpenApp(name); s != nil || err == nil || !strings.Contains(err.Error(), "app name") {
			t.Errorf("accepted app name %q or wrong error: %v", name, err)
		}
		if s, err := persist.OpenApp("gallery", persist.WithStoreName(name)); s != nil || err == nil || !strings.Contains(err.Error(), "store name") {
			t.Errorf("accepted store name %q or wrong error: %v", name, err)
		}
	}
}
