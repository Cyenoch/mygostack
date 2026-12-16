//go:build !wasip1

package persist

import (
	"fmt"
	"strings"

	"github.com/Cyenoch/mygostack/db"
)

// OpenApp opens UserConfigDir/appName/preferences on native platforms or the
// appName.prefs.v1 localStorage namespace in browsers. WithStoreName replaces
// the directory name and selects appName/name in browsers for custom stores.
// App and store names are limited to 128 ASCII characters each. They accept
// letters, digits, hyphens, underscores and interior dots.
// Open errors are returned to the caller, who may explicitly choose OpenMemory.
func OpenApp(appName string, opts ...Option) (*db.Store, error) {
	if !validName(appName) {
		return nil, fmt.Errorf("persist: invalid app name %q", appName)
	}
	s := configure(opts)
	if !validName(s.storeName) {
		return nil, fmt.Errorf("persist: invalid store name %q", s.storeName)
	}
	store, err := openApp(appName, s)
	if err != nil {
		return nil, fmt.Errorf("persist: opening %q store %q: %w", appName, s.storeName, err)
	}
	return store, nil
}

func validName(name string) bool {
	if name == "" || len(name) > 128 || name[0] == '.' || name[len(name)-1] == '.' || strings.Contains(name, "..") {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	// Windows reserves device names even with a file extension.
	base, _, _ := strings.Cut(name, ".")
	base = strings.ToUpper(base)
	switch base {
	case "CON", "PRN", "AUX", "NUL":
		return false
	}
	return !(len(base) == 4 && (base[:3] == "COM" || base[:3] == "LPT") && base[3] >= '1' && base[3] <= '9')
}
