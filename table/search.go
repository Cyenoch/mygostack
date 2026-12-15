package table

import (
	"errors"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"
)

// ParseSortSpecs decodes repeated sort parameters in priority order. A leading
// minus means descending. IDs must be unique, allowlisted and start without '-'.
func ParseSortSpecs(specs, allowed []string) ([]ui.SortOrder, error) {
	if len(specs) > len(allowed) {
		return nil, errors.New("table: too many sort parameters")
	}
	orders := make([]ui.SortOrder, 0, len(specs))
	seen := make(map[string]bool, len(specs))
	for _, spec := range specs {
		id, desc := strings.CutPrefix(spec, "-")
		if id == "" || strings.HasPrefix(id, "-") || seen[id] || !slices.Contains(allowed, id) {
			return nil, errors.New("table: invalid or duplicate sort parameter")
		}
		seen[id] = true
		orders = append(orders, ui.SortOrder{Column: id, Descending: desc})
	}
	return orders, nil
}

// FormatSortSpecs encodes the first order for each column for URL.Values["sort"].
func FormatSortSpecs(orders []ui.SortOrder) []string {
	specs := make([]string, 0, len(orders))
	seen := make(map[string]bool, len(orders))
	for _, o := range orders {
		if o.Column == "" || strings.HasPrefix(o.Column, "-") {
			panic("table: invalid sort ID: " + o.Column)
		}
		if seen[o.Column] {
			continue
		}
		seen[o.Column] = true
		spec := o.Column
		if o.Descending {
			spec = "-" + o.Column
		}
		specs = append(specs, spec)
	}
	return specs
}
