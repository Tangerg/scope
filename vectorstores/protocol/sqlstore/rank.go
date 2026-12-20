package sqlstore

import (
	"cmp"
	"slices"
	"strings"

	"github.com/Tangerg/scope/core/vectorstore"
)

// Ranked keeps native distance through the cross-page merge; conversion to a
// public score can round distinct distances to the same value.
type Ranked struct {
	Result   vectorstore.SearchResult
	Distance float64
}

// MergeNearest retains at most limit results, ordered by distance then binary
// document ID. The caller supplies the nonnegative limit of an admitted query.
func MergeNearest(ranked, page []Ranked, limit int) []Ranked {
	ranked = append(ranked, page...)
	slices.SortFunc(ranked, func(a, b Ranked) int {
		return cmp.Or(cmp.Compare(a.Distance, b.Distance), strings.Compare(a.Result.Document.ID, b.Result.Document.ID))
	})
	return slices.Delete(ranked, min(len(ranked), limit), len(ranked))
}
