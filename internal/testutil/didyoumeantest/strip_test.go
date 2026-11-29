package didyoumeantest

import "testing"

func TestStrip(t *testing.T) {
	t.Parallel()

	for in, want := range map[string]string{
		`{"code":"X","details":{"did_you_mean":"AGG_SUM","slot":"a"},"message":"unknown aggregation type: AGG_SUMM (did you mean AGG_SUM?)"}`: `{"code":"X","details":{"slot":"a"},"message":"unknown aggregation type: AGG_SUMM"}`,
		`{"a":1,"did_you_mean":"B"}`:              `{"a":1}`,
		`{"did_you_mean":"B"}`:                    `{}`,
		`{\"did_you_mean\":\"B\",\"type\":\"C\"}`: `{\"type\":\"C\"}`,
		`map[did_you_mean:AGG_SUM type:AGG_SUMM]`: `map[type:AGG_SUMM]`,
		`unchanged`: `unchanged`,
	} {
		if got := Strip(in); got != want {
			t.Errorf("Strip(%s) = %s, want %s", in, got, want)
		}
	}
}
