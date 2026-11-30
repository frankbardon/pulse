package pulse

import (
	"context"
	stderrors "errors"
	"strings"
	"testing"

	"github.com/frankbardon/pulse/errors"
	"github.com/frankbardon/pulse/types"
	"github.com/spf13/afero"
)

// TestMissingCohortPathDetail_PredictMatchesRuntime: a request naming a
// missing cohort (or the missing archive of an anchor) is
// SERVICE_RESOURCE with the same details.path from Predict and from
// Process: the file that failed to open, the archive of an anchor.
func TestMissingCohortPathDetail_PredictMatchesRuntime(t *testing.T) {
	t.Parallel()
	p, err := New(Options{FS: afero.NewMemMapFs()})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	pathOf := func(t *testing.T, side string, err error) string {
		t.Helper()
		var ce *errors.CodedError
		if !stderrors.As(err, &ce) || ce.Code != errors.SERVICE_RESOURCE {
			t.Fatalf("%s: error %v, want SERVICE_RESOURCE", side, err)
		}
		got, _ := ce.Details["path"].(string)
		if got == "" {
			t.Fatalf("%s: no details.path in %v (%q)", side, ce.Details, ce.Message)
		}
		return got
	}
	for _, cohort := range []types.Cohort{
		{Filename: "missing.pulse"},
		{Filename: "missing.pulse", DataDir: "waves"},
		{Filename: "gone.pulse#s1.pulse"},
	} {
		t.Run(cohort.DataDir+"/"+cohort.Filename, func(t *testing.T) {
			req := func() *Request {
				c := cohort
				return &types.Request{Cohort: &c, Aggregations: []*types.Aggregation{{Type: types.AGG_COUNT}}}
			}
			_, perr := p.Predict(ctx, req())
			_, rerr := p.Process(ctx, req())
			pp, rp := pathOf(t, "predict", perr), pathOf(t, "process", rerr)
			if pp != rp {
				t.Fatalf("details.path: predict %q, process %q", pp, rp)
			}
			if want := strings.SplitN(resolveCohortPath(&cohort), "#", 2)[0]; pp != want {
				t.Fatalf("details.path = %q, want the file that failed, %q", pp, want)
			}
		})
	}
}
