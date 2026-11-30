package processing

import (
	"reflect"
	"strconv"
	"testing"

	"github.com/frankbardon/pulse/types"
)

// keyRankSourceGrouper is a grouper the engine did not build (the root
// adapter's shape): its order rides KeyRankSource, not keyOrderer.
type keyRankSourceGrouper struct {
	rank func(string) (float64, bool)
}

func (keyRankSourceGrouper) Group([]*Record, string) (map[string][]*Record, error) { return nil, nil }

func (g keyRankSourceGrouper) KeyRankFunc() func(string) (float64, bool) { return g.rank }

var _ KeyRankSource = keyRankSourceGrouper{}

// TestKeyOrderFilter_KeyRankSource: a non-nil KeyRankFunc orders keys by
// rank, stragglers after the ranked keys alphabetically, on every
// emission path that reads includeFilterOf / axisOrderFilter; a nil one
// is no order at all — a nil filter, the sort.Strings path.
func TestKeyOrderFilter_KeyRankSource(t *testing.T) {
	t.Parallel()

	numeric := func(k string) (float64, bool) {
		v, err := strconv.ParseFloat(k, 64)
		return v, err == nil
	}
	keys := []string{"over", "10", "-1", "2", "high", "-10"}
	ranked := keyRankSourceGrouper{rank: numeric}
	want := []string{"-10", "-1", "2", "10", "high", "over"}
	if got := orderKeysByInclude(includeFilterOf(ranked), keys); !reflect.DeepEqual(got, want) {
		t.Errorf("ranked keys = %v, want %v", got, want)
	}
	if f := axisOrderFilter(&types.Group{}, ranked); !f.ordered() {
		t.Error("crosstab axis over a ranked source carries no order")
	}

	unranked := keyRankSourceGrouper{}
	if f := keyOrderFilter(unranked); f != nil {
		t.Errorf("nil KeyRankFunc gave filter %+v, want nil", f)
	}
	if got := orderKeysByInclude(includeFilterOf(unranked), keys); !reflect.DeepEqual(got, []string{"-1", "-10", "10", "2", "high", "over"}) {
		t.Errorf("unranked keys = %v, want string order", got)
	}
}
