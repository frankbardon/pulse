package descriptor

import "github.com/frankbardon/pulse/descriptor"

// overlayInterpretations is the Interpretation registry for the
// OVERLAY_* kinds, keyed by kind: every Inferential kind (the set
// TestOverlayCapabilities_InferentialFlag pins) plus the four descriptive
// OVERLAY_ZSCORE_* kinds. builtinInterpretations assembles it with the
// other category maps.
//
// Field paths follow where each kind really puts its numbers (see the
// internal/processing/overlay*.go handlers): a SCALAR kind fills
// payload.scalar plus the layer summary; a MATRIX kind fills
// cells.value; a SERIES kind fills each series entry's summary, which is
// what summary.<key> names on a series kind. Slot quirks:
// OVERLAY_CHISQ_VS_REF carries its p-value in scalar (the chi-square is
// in summary.statistic) and OVERLAY_T_VS_REF / OVERLAY_Z_VS_REF carry
// theirs in summary.statistic. Every field that holds a p-value cites
// the shared rule set; the guidance lint's pValueFieldsByOperator names
// the slots whose path does not say p_value.
//
// The ZSCORE_* readings carry no bands on purpose: no published
// convention bands a descriptive z-score of this kind, and the
// familiar 1.96 / 2.58 cut-offs are critical values of a test statistic
// whose standard error is known, which these are not
// (testdata/conventions.json lists them under excluded). Each deferred
// summary.parameters.* path is proved emitted by an
// overlayInterpretationProbes host fixture in internal/service.
var overlayInterpretations = map[string][]descriptor.Interpretation{
	"OVERLAY_CHISQ_COL":                     interpOverlayChiSqCol,
	"OVERLAY_CHISQ_MATRIX":                  interpOverlayChiSqMatrix,
	"OVERLAY_CHISQ_ROW":                     interpOverlayChiSqRow,
	"OVERLAY_CHISQ_VS_POP":                  interpOverlayChiSqVsPop,
	"OVERLAY_CHISQ_VS_REF":                  interpOverlayChiSqVsRef,
	"OVERLAY_CORRESPONDENCE":                interpOverlayCorrespondence,
	"OVERLAY_FISHER_EXACT_CELL":             interpOverlayFisherExactCell,
	"OVERLAY_KS_VS_POP":                     interpOverlayKSVsPop,
	"OVERLAY_MARKOV":                        interpOverlayMarkov,
	"OVERLAY_PAIRWISE_PROBIT_T":             interpOverlayPairwiseProbitT,
	"OVERLAY_PAIRWISE_PROP_Z":               interpOverlayPairwisePropZ,
	"OVERLAY_PAIRWISE_TWO_MEANS_Z":          interpOverlayPairwiseTwoMeansZ,
	"OVERLAY_PAIRWISE_WEIGHTED_TWO_MEANS_Z": interpOverlayPairwiseWeightedTwoMeansZ,
	"OVERLAY_PAIRWISE_WELCH_T":              interpOverlayPairwiseWelchT,
	"OVERLAY_PROP_Z_CELL":                   interpOverlayPropZCell,
	"OVERLAY_PROP_Z_PANEL":                  interpOverlayPropZPanel,
	"OVERLAY_PROP_Z_VS_PRIOR":               interpOverlayPropZVsPrior,
	"OVERLAY_MATRIX_GROUP_SUMMARY":          interpOverlayMatrixGroupSummary,
	"OVERLAY_RAKE":                          interpOverlayRake,
	"OVERLAY_RETENTION":                     interpOverlayRetention,
	"OVERLAY_STD_RESIDUAL":                  interpOverlayStdResidual,
	"OVERLAY_SYMMETRY":                      interpOverlaySymmetry,
	"OVERLAY_T_CELL":                        interpOverlayTCell,
	"OVERLAY_T_VS_PRIOR":                    interpOverlayTVsPrior,
	"OVERLAY_T_VS_REF":                      interpOverlayTVsRef,
	"OVERLAY_Z_CELL":                        interpOverlayZCell,
	"OVERLAY_Z_VS_PRIOR":                    interpOverlayZVsPrior,
	"OVERLAY_Z_VS_REF":                      interpOverlayZVsRef,
	"OVERLAY_ZSCORE_VS_MARGIN":              interpOverlayZScoreVsMargin,
	"OVERLAY_ZSCORE_VS_POP":                 interpOverlayZScoreVsPop,
	"OVERLAY_ZSCORE_VS_ROLLING":             interpOverlayZScoreVsRolling,
	"OVERLAY_ZSCORE_VS_TOTAL":               interpOverlayZScoreVsTotal,
}

// Shared caveat sentences, so sibling kinds say the same thing the same
// way.
const (
	overlayCellMultiComp = "Every cell is a separate test and Pulse reports the p-values raw: with many cells some small ones turn up by luck, " +
		"so before flagging cells adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted."
	overlayPairMultiComp = "Every cell is one pair at one level of the other axis, and Pulse reports the p-values raw: with many pairs some small ones " +
		"turn up by luck, so before flagging pairs adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted."
	overlayGroupMultiComp = "Every group is a separate test and Pulse reports the p-values raw: with many groups some small ones turn up by luck, " +
		"so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted."
	overlayPlaceholderP = "Without a mean and a variance in the components (AGG_WELFORD or another moment-carrying measure) the overlay needs the " +
		"variance and sample-size params, and is refused without them; the p-value then describes those values, not each cell's own spread."
	overlayNoEffectSize = "The layer does not report an effect size: read the gap itself (for example OVERLAY_DELTA_VS_REF) for how big a difference is."
	overlayPairNoEffect = "The layer does not report an effect size: read the two cell values for how big each gap is."
	overlayChiSqScale   = "Chi-square grows with the counts and with the number of cells, so it does not measure how strongly the categories are associated; " +
		"read the p-value for the test and the cell values (or TEST_CHISQ's Cramer's V on raw rows) for strength."
	overlayZScoreNoBands = "There are no sourced bands for reading this z-score: the familiar 1.96 / 2.58 cut-offs are critical values of a test " +
		"statistic built from a standard error, and this value is built from a spread of values instead, so it has no p-value behind it."
)

var (
	// overlayPairLetters is the letters part every pairwise kind writes
	// under params.letters (U47 #327).
	overlayPairLetters = descriptor.Interpretation{
		Field: "parts.letters.cells.value",
		Means: "Significance letters for this host cell: its column's (or row's) letter, and in above the letters of the same-group columns it is significantly higher than here.",
		Caveats: []string{
			"Significant means significant_adjusted when a multiplicity correction ran on the layer, else a raw p below 0.05 (or params.letters.alpha); higher lists every column this one beats, significant or not.",
			"Letters compare only within one group (a pair_along_dim bucket), restart at A in each, and a column with nothing to compare to (the implicit Total) gets none.",
			"A letter says a gap is unlikely to be chance, not that it is large: read the cell values for size.",
		},
	}
)

// zScoreSign is the direction reading every ZSCORE_* kind shares.
var zScoreSign = map[string]string{
	"+": "the value sits above its centre",
	"-": "the value sits below its centre",
}

// --- Chi-square family -------------------------------------------------

var (
	interpOverlayChiSqMatrix = []descriptor.Interpretation{
		{
			Field: "scalar",
			Means: "The chi-square statistic for the whole crosstab, also in summary.statistic: the sum over cells of (observed - expected)^2 / expected, " +
				"where expected is the count the row and column totals predict if the two fields were independent. 0 means the table matches that " +
				"pattern exactly; how far above 0 is unusual depends on summary.parameters.df, so read summary.p_value rather than the raw value.",
			Caveats: []string{
				overlayChiSqScale,
				"No continuity (Yates) correction is applied unless params.correct is set (a 2x2 host only).",
			},
		},
		{
			Field: "summary.statistic",
			Means: "The same chi-square statistic as scalar.",
		},
		{
			Field:  "summary.p_value",
			Shared: SharedPValue,
			Caveats: []string{
				"It comes from the chi-square approximation, which is unreliable when expected counts fall below about 5; Pulse warns (PULSE_OVERLAY_EXPECTED_LOW) when they do.",
				"It is meaningful only when the cells count independent rows (AGG_COUNT); on sums or averages it is not a valid p-value.",
				"On a probability-weighted host the table is first scaled to its effective sample size (summary.parameters.n_eff): a first-order Kish approximation, not the Rao-Scott correction survey software applies.",
			},
		},
		{
			Field: "summary.parameters.df",
			Means: "Degrees of freedom of the chi-square reference curve: (rows - 1) x (columns - 1) of the host crosstab.",
			Caveats: []string{
				"It reflects the table's shape, not its number of rows of data.",
				"A row or column whose total is 0 adds nothing to the statistic but still counts in df, which makes the p-value too large; drop empty rows and columns from the host first.",
			},
		},
	}

	interpOverlaySymmetry = []descriptor.Interpretation{
		{
			Field: "scalar",
			Means: "The symmetry chi-square, also in summary.statistic: over every pair of states, the squared gap between moves one way and moves back, " +
				"divided by all moves between the two. 0 means every pair moved both ways equally; read summary.p_value rather than the raw value.",
			Caveats: []string{
				"null means nobody changed state (every pair is empty), so there is nothing to test.",
				"It does not say which pair is lopsided or in which direction: compare each cell with its mirror cell across the diagonal.",
				"With params.exact on a 2x2 it is instead n_12, the moves from the first state to the second (summary.parameters.exact is 1); on a larger table it stays the chi-square.",
			},
		},
		{
			Field: "summary.statistic",
			Means: "The same figure as scalar: the symmetry chi-square, or n_12 under params.exact on a 2x2.",
		},
		{
			Field:  "summary.p_value",
			Shared: SharedPValue,
			Caveats: []string{
				"It comes from the chi-square approximation, which is unreliable when a pair of states has fewer than about 10 moves; Pulse warns (PULSE_OVERLAY_EXPECTED_LOW) when one does. Set params.exact for an exact p on small counts, on any table size.",
				"It is meaningful only when each cell counts units seen twice (AGG_COUNT of paired before and after answers); on independent samples use OVERLAY_CHISQ_MATRIX.",
				"On a probability-weighted host the table is first scaled to its effective sample size (summary.parameters.n_eff): a first-order Kish approximation, not a design-based correction.",
			},
		},
		{
			Field: "summary.parameters.df",
			Means: "Degrees of freedom: the number of pairs of states with at least one move between them (k(k - 1) / 2 for k states when none is empty).",
		},
		{
			Field: "summary.parameters.states",
			Means: "How many states the test compared: the row and column keys together, matched by key.",
		},
		{
			Field: "summary.parameters.discordant",
			Means: "How many units changed state: every count off the diagonal. The test reads only these; units that stayed put do not count.",
		},
		{
			Field: "summary.parameters.pairs_dropped",
			Means: "How many pairs of states had no move either way: they carry no information and leave the test, lowering df.",
		},
		{
			Field: "summary.parameters.continuity_corrected",
			Means: "1 when the 2x2 continuity correction was applied (it shrinks the gap between the two off-diagonal counts by 1, making the test more cautious), 0 otherwise.",
		},
		{
			Field: "summary.parameters.exact",
			Means: "1 when the p-value is exact (params.exact): the binomial McNemar test on a 2x2, the exact Bowker test on a larger table. No chi-square approximation, so it holds on small counts; df is then absent.",
		},
		{
			Field: "summary.parameters.odds_ratio",
			Means: "Under params.exact, the discordant odds ratio n_12 / n_21: moves from the first state to the second per move back. " +
				"1 means switching is balanced; above 1 more units moved to the second state, below 1 more moved back.",
			Caveats: []string{
				"null when nobody changed state, and when every move went from the first state to the second (n_21 is 0: the ratio is unbounded).",
				"It is absent without params.exact; read it beside its interval, which is wide when few units changed state.",
			},
		},
		{
			Field: "summary.parameters.odds_ratio_ci_lower",
			Means: "Lower end of the exact confidence interval (at conf_level) for the odds ratio: the exact binomial interval for n_12 out of the units that changed state, turned into odds. 0 when n_12 is 0.",
		},
		{
			Field: "summary.parameters.odds_ratio_ci_upper",
			Means: "Upper end of the exact confidence interval (at conf_level) for the odds ratio; null when n_21 is 0 (unbounded). An interval that spans 1 is compatible with balanced switching.",
		},
		{
			Field: "summary.parameters.conf_level",
			Means: "Under params.exact, the coverage the odds-ratio interval was built at (params.conf_level, 0.95 by default).",
		},
	}

	interpOverlayChiSqRow = []descriptor.Interpretation{
		{
			Field: "summary.statistic",
			Means: "In each series entry (one per crosstab row): chi-square for that row's counts against the counts its row total would give at the " +
				"table's overall column shares. 0 means the row's mix matches the overall mix; read the entry's p_value rather than the raw value.",
			Caveats: []string{
				overlayChiSqScale,
				"The overall column shares include the row itself, so a row that holds most of the table pulls them toward itself and reads closer to 0.",
			},
		},
		{
			Field:  "summary.p_value",
			Shared: SharedPValue,
			Caveats: []string{
				"Every row is a separate test and Pulse reports the p-values raw: with many rows some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.",
				"It comes from the chi-square approximation; Pulse warns once per row whose expected counts fall below 5. A row with a zero total gets no value (NaN).",
			},
		},
		{
			Field: "summary.parameters.df",
			Means: "In each series entry: degrees of freedom of the row's chi-square, columns - 1, the same for every row.",
		},
	}

	interpOverlayChiSqCol = []descriptor.Interpretation{
		{
			Field: "summary.statistic",
			Means: "In each series entry (one per crosstab column): chi-square for that column's counts against the counts its column total would give " +
				"at the table's overall row shares. 0 means the column's mix matches the overall mix; read the entry's p_value rather than the raw value.",
			Caveats: []string{
				overlayChiSqScale,
				"The overall row shares include the column itself, so a column that holds most of the table pulls them toward itself and reads closer to 0.",
			},
		},
		{
			Field:  "summary.p_value",
			Shared: SharedPValue,
			Caveats: []string{
				"Every column is a separate test and Pulse reports the p-values raw: with many columns some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.",
				"It comes from the chi-square approximation; Pulse warns once per column whose expected counts fall below 5. A column with a zero total gets no value (NaN).",
			},
		},
		{
			Field: "summary.parameters.df",
			Means: "In each series entry: degrees of freedom of the column's chi-square, rows - 1, the same for every column.",
		},
	}

	interpOverlayChiSqVsPop = []descriptor.Interpretation{
		{
			Field: "scalar",
			Means: "The chi-square statistic, also in summary.statistic: the subset's category counts against the counts the population's shares " +
				"predict at the subset's size, with the shares rescaled over the compared categories (population nulls are left out). 0 means the subset's mix matches the population's; read summary.p_value rather than the raw value.",
			Caveats: []string{
				"It grows with the subset's size, so a very big subset gives a big value for a slight shift in mix; OVERLAY_INDEX_VS_POP shows which categories moved and by how much.",
			},
		},
		{
			Field: "summary.statistic",
			Means: "The same chi-square statistic as scalar.",
		},
		{
			Field:  "summary.p_value",
			Shared: SharedPValue,
			Caveats: []string{
				"The population's shares are treated as known and fixed; when the subset is a big part of the population the two overlap and the p-value is only approximate.",
				"With a single category there is nothing to compare and the p-value is NaN.",
			},
		},
		{
			Field: "summary.parameters.df",
			Means: "Degrees of freedom: the number of compared categories, minus 1. The compared categories are the subset's facet values that the population also shows plus, when the subset's listing is complete, every population category the subset lacks, counted at 0.",
			Caveats: []string{
				"When discrete_top_k cuts the subset's listing (truncated_at above 0), a population category missing from it may still hold subset rows below the top K, so only the listed values are compared; a departure made of absent categories is then understated. Leave discrete_top_k unset to test every category.",
				"A subset category the population never shows is impossible under the population's mix, so it cannot be tested: it is left out of the statistic, the subset's total and df, and Pulse warns (PULSE_OVERLAY_REF_ZERO) once per such category. Read those warnings as departures in their own right.",
			},
		},
	}

	interpOverlayChiSqVsRef = []descriptor.Interpretation{
		{
			Field:  "scalar",
			Shared: SharedPValue,
			Caveats: []string{
				"On this kind the scalar holds the p-value (the same value as summary.p_value), not the chi-square; the chi-square is in summary.statistic.",
				"By default the reference mix is treated as fixed, so its own sampling uncertainty is ignored and with a small reference the p-value comes out too small; when the reference is itself a sample, set params.reference_kind to sample for the two-sample homogeneity test.",
			},
		},
		{
			Field:  "summary.p_value",
			Shared: SharedPValue,
			Caveats: []string{
				"It is the same value as scalar; see that reading for why a small reference makes it too small.",
			},
		},
		{
			Field: "summary.statistic",
			Means: "The chi-square statistic: the target's cell counts against the counts the reference's cell shares predict at the target's total. " +
				"0 means the two tables have the same mix; read the p-value rather than the raw value.",
			Caveats: []string{
				overlayChiSqScale,
				"Cells the reference never shows (reference count 0) are left out of the statistic, the target's total and df, so the target is compared over the cells both share. " +
					"Target counts in such a cell are impossible under the reference mix: Pulse warns (PULSE_OVERLAY_REF_ZERO) once per cell. Read those warnings as departures in their own right.",
				"Under params.reference_kind sample a row or column level one table lacks entirely is read as zero counts on that side, and summary.zero_read_levels lists those levels. " +
					"A zero read this way pushes the statistic up: check the list before reading a small p-value as a difference in mix, since a filter or label binding that drops a level on one side looks the same.",
			},
		},
		{
			Field: "summary.parameters.df",
			Means: "Degrees of freedom: the number of cells present in both requests with a positive reference count, minus 1.",
			Caveats: []string{
				"Because the reference shares are taken as fixed, df is cells - 1, not the (rows - 1) x (columns - 1) of a test that treats both tables as samples (TEST_CHISQ on stacked rows).",
			},
		},
	}
)

// --- Per-cell and pairwise tests ----------------------------------------

var (
	interpOverlayFisherExactCell = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided exact p-value of its own 2x2 table: this row versus the rest, by this column versus the rest.",
				"It does not say which way or how far the cell departs: compare the cell's count with what its row and column totals predict (or an OVERLAY_INDEX_VS_MARGIN layer) for direction and size.",
				overlayCellMultiComp,
			},
		},
	}

	interpOverlayCorrespondence = []descriptor.Interpretation{
		{
			Field: "summary.statistic",
			Means: "In each series entry (one per dimension, dim_1 first): the dimension's principal inertia, the part of the table's association it accounts for. " +
				"On the layer summary: the total inertia, the chi-square statistic divided by the grand total; 0 means rows and columns are independent.",
			Caveats: []string{
				"Inertia is scale-free: it does not grow with the sample size, so compare it across tables of different sizes, not the chi-square.",
			},
		},
		{
			Field: "summary.parameters.share",
			Means: "In each series entry: the dimension's share of the total inertia (0 to 1); cumulative_share adds the dimensions before it.",
			Caveats: []string{
				"A map of the first two dimensions shows only their cumulative share of the table; a low share means much of the association is not on the map.",
			},
		},
		{
			Field: "parts.row_coordinates.cells.value",
			Means: "Each row's position on a dimension (columns dim_1, dim_2, ...). Rows with similar profiles across the columns sit close together; " +
				"a row far from the origin departs most from the average profile.",
			Caveats: []string{
				"The sign of a dimension is arbitrary: Pulse orients it so the column point that weighs most on it is positive; read which points share a side, not left or right.",
				"In the symmetric map (the default) rows and columns are both scaled by the dimension's singular value; the distance between a row and a column point is not directly interpretable there.",
			},
		},
		{
			Field: "parts.column_coordinates.cells.value",
			Means: "Each column's position on a dimension, read like the row coordinates: columns with similar profiles across the rows sit close together.",
			Caveats: []string{
				"In a row_principal map the columns are standard coordinates (vertices the rows are pulled toward); in a column_principal map the rows are.",
			},
		},
		{
			Field: "parts.row_quality.summary.statistic",
			Means: "In each series entry: how well the retained dimensions show the row (0 to 1) — the share of the row's distance from the average profile they capture. Near 1 the map shows the row faithfully.",
			Caveats: []string{
				"A row whose profile equals the average profile has no distance to show and gets no value (null).",
			},
		},
		{
			Field: "parts.column_quality.summary.statistic",
			Means: "In each series entry: how well the retained dimensions show the column (0 to 1), read like the row quality.",
		},
		{
			Field: "parts.row_contribution.cells.value",
			Means: "The row's share (0 to 1) of a dimension's inertia; each dimension's row contributions sum to 1. The rows with the largest contributions are the ones that define the dimension.",
		},
		{
			Field: "parts.column_contribution.cells.value",
			Means: "The column's share (0 to 1) of a dimension's inertia; each dimension's column contributions sum to 1.",
		},
		{
			Field: "parts.row_distance.cells.value",
			Means: "How different two rows' profiles across the columns are (0 = identical mixes), each squared gap divided by the column's mass so rare columns count more. " +
				"It is the full-table distance the map approximates; 0 on the diagonal.",
			Caveats: []string{
				"It ignores the row totals: two rows with the same mix are 0 apart however different their sizes.",
				"The map shows these distances only as well as the rows' quality allows; read this part, not the map, when the retained share is low.",
			},
		},
		{
			Field: "parts.column_distance.cells.value",
			Means: "How different two columns' profiles across the rows are, read like the row distance, each squared gap divided by the row's mass.",
		},
	}

	interpOverlayMarkov = []descriptor.Interpretation{
		{
			Field: "cells.value",
			Means: "The probability (0 to 1) of moving from the row's state to the column's state in one period; each row adds up to 1. The step_<n> parts read the same way over n periods.",
			Caveats: []string{
				"A row built from few moves gives noisy probabilities, and every projection compounds that noise.",
			},
		},
		{
			Field: "parts.steady_state.summary.statistic",
			Means: "In each series entry: the share of the population that would sit in the state in the long run if the switching probabilities never change; the shares add up to 1.",
			Caveats: []string{
				"It is a what-if, not a forecast: it assumes today's switching behaviour holds forever, and it is absent when the chain has no single long-run mix.",
			},
		},
		{
			Field: "parts.absorption_time.summary.statistic",
			Means: "In each series entry: the expected number of periods a member starting in the state takes to first reach one of the absorbing states (for example churned).",
			Caveats: []string{
				"null means the state can wander into a group of states it never leaves without reaching an absorbing one, so the expected time is infinite.",
			},
		},
		{
			Field: "summary.parameters.classes",
			Means: "The number of communicating classes: groups of states that can all reach one another. 1 means every state can reach every other; more (an absorbing churned state is its own class) means there is no single long-run mix, so steady_state is absent.",
		},
	}

	interpOverlayRetention = []descriptor.Interpretation{
		{
			Field: "summary.statistic",
			Means: "In each series entry: the stay rate, the share (0 to 1) of the starting state's units that were still in the same state at the end.",
			Caveats: []string{
				"null when the starting state's row total is 0: there is no one to retain, so the rate is undefined, not 0.",
				"A starting state with few units gives a noisy rate; read it beside summary.parameters.from_total.",
			},
		},
		{
			Field: "summary.parameters.switch",
			Means: "The switch rate: the share (0 to 1) of the starting state's units that ended in another state other than a named absorbing one. In each entry it is that state's rate; on the layer it pools every reported state.",
		},
		{
			Field: "summary.parameters.churn",
			Means: "The churn rate, present only with params.absorbing: the share (0 to 1) of the starting state's units that ended in a named absorbing state; stay, switch and churn add up to 1.",
		},
		{
			Field: "summary.parameters.from_total",
			Means: "In each series entry: the starting state's row total, the number of units (or, on a weighted host, the sum of weights) the rates divide by.",
		},
	}

	interpOverlayMatrixGroupSummary = []descriptor.Interpretation{
		{
			Field: "cells.value",
			Means: "The cell's average across the groups: each group's matrix value for the pair, averaged with every group counting once.",
			Caveats: []string{
				"Read it beside parts.range: a mean over groups that disagree hides that disagreement.",
			},
		},
		{
			Field: "parts.range.cells.value",
			Means: "How far apart the groups sit on the cell: the largest group value minus the smallest (0 when one group fed it).",
		},
		{
			Field: "parts.n_groups.cells.value",
			Means: "How many groups had a defined value for the cell; null cells elsewhere in the layer have 0 here.",
		},
	}

	interpOverlayRake = []descriptor.Interpretation{
		{
			Field: "cells.value",
			Means: "The raked count for the cell: the table rescaled so its row and column totals match the targets while keeping its internal pattern.",
			Caveats: []string{
				"Read it only when summary.parameters.converged is 1; otherwise the margins are still off their targets.",
			},
		},
		{
			Field: "parts.factors.cells.value",
			Means: "How much the cell was scaled: the raked count over the observed one (above 1 = scaled up). null where the observed cell was 0, which stays 0.",
			Caveats: []string{
				"Very large or very small factors mean the targets sit far from the sample, and the raked cells lean heavily on few records.",
			},
		},
		{
			Field: "summary.parameters.converged",
			Means: "1 when every fitted margin is within the tolerance of its target, 0 when the fit stopped at max_iter first (the table still ships, with a warning).",
		},
		{
			Field: "summary.parameters.residual",
			Means: "The largest relative gap left between a fitted margin and its target (0.01 = 1%).",
		},
	}

	interpOverlayStdResidual = []descriptor.Interpretation{
		{
			Field: "cells.value",
			Means: "The cell's adjusted standardized residual: (observed - expected) divided by its standard error, where expected is the count the row and column totals predict " +
				"if the two fields were independent. Under independence it is about standard normal, so a value beyond plus or minus 1.96 is unusual at the 5% level; " +
				"the cells with the largest absolute values are the ones driving the table's chi-square.",
			Sign: map[string]string{
				"+": "the cell holds more cases than its row and column totals predict",
				"-": "the cell holds fewer cases than its row and column totals predict",
			},
			Caveats: []string{
				"A cell whose expected count is 0 (an empty row or column) has no residual and is null.",
				"It is meaningful only when the cells count independent rows (AGG_COUNT); on sums or averages it is not a valid residual.",
				"On a probability-weighted host the table is first scaled to its effective sample size (summary.parameters.n_eff): a first-order Kish approximation, not the Rao-Scott correction.",
			},
		},
		{
			Field: "parts.expected.cells.value",
			Means: "The count the cell would hold if the row and column fields were independent: its row total times its column total, divided by the grand total.",
			Caveats: []string{
				"On a probability-weighted host it is on the effective-sample-size scale, not the weighted-total scale.",
			},
		},
		{
			Field:  "parts.p.cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided normal p-value of its own residual; it says how surprising the departure is, the residual says which way.",
				"It comes from a normal approximation that weakens when expected counts fall below about 5; Pulse warns (PULSE_OVERLAY_EXPECTED_LOW) when they do.",
				overlayCellMultiComp,
			},
		},
	}

	interpOverlayPropZCell = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided p-value comparing the target's share (cell / row total) with the reference's share in the same cell.",
				"A cell whose row total is missing or zero on either side is NaN, with a warning (PULSE_OVERLAY_REF_ZERO): it gets no test.",
				"The normal approximation needs roughly 10 successes and 10 failures on each side; with fewer the p-value is unreliable.",
				overlayCellMultiComp,
				overlayNoEffectSize,
			},
		},
	}

	interpOverlayPropZPanel = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds a list of two-sided p-values, one per pair of requests, in upper-triangle order with the reference at index 0: " +
					"(0,1), (0,2), ..., (1,2), ...; M requests give M(M-1)/2 entries.",
				"The number of tests is cells times pairs, so it grows fast: with many cells and pairs some small p-values turn up by luck. " +
					"Pulse reports them raw; to adjust for multiple comparisons set multiplicity on the overlay, which adds payload.p_adjusted (every list entry joins the family).",
				"The normal approximation needs roughly 10 successes and 10 failures per side.",
				"A pair involving a slot whose row margin is missing or zero is NaN, with a warning: it gets no test.",
				"The layer does not report an effect size: compare the slots' cell shares (cell / row total) for how big each gap is.",
			},
		},
	}

	interpOverlayPairwisePropZ = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided pooled two-proportion z-test p-value for one pair of rows (or columns), named by the pair-axis key; it is absent when a leg is unreadable or the test is degenerate.",
				overlayPairMultiComp,
				"The normal approximation needs roughly 10 successes and 10 failures per leg, and an n_source or p_source that does not match the cell values skips pairs.",
				overlayPairNoEffect,
			},
		},
		overlayPairLetters,
	}

	interpOverlayPairwiseProbitT = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided p-value for one pair, from a t curve on n_i + n_j - 2 degrees of freedom after a probit transform of each share; it is absent when a leg is unreadable or the test is degenerate.",
				"The probit simplification differs from the textbook two-proportion test (OVERLAY_PAIRWISE_PROP_Z), so the two give different p-values for the same cells.",
				"Its standard error is the convention sqrt(1/n_i + 1/n_j), not the spread a probit-scale share actually has, so the p-value is a market-research convention rather than a calibrated test; Pulse reproduces that formula exactly, and no standard statistics package offers it as a test.",
				overlayPairMultiComp,
				overlayPairNoEffect,
			},
		},
		overlayPairLetters,
	}

	interpOverlayPairwiseWelchT = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided Welch t-test p-value for one pair of means, with Welch-Satterthwaite degrees of freedom; it is absent when a leg is unreadable or the test is degenerate.",
				"Each mean should be roughly normal: safe for big cells, risky for small skewed ones.",
				overlayPairMultiComp,
				overlayPairNoEffect,
			},
		},
		overlayPairLetters,
	}

	interpOverlayPairwiseTwoMeansZ = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided z-test p-value for one pair of means, read from the normal curve; it is absent when a leg is unreadable or the test is degenerate.",
				"With small cells the normal curve gives p-values that are too small; OVERLAY_PAIRWISE_WELCH_T is the safer reading there.",
				overlayPairMultiComp,
				overlayPairNoEffect,
			},
		},
		overlayPairLetters,
	}

	interpOverlayPairwiseWeightedTwoMeansZ = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided z-test p-value for one pair of weighted means; params.n_basis sets the sample size (sum of weights, or Kish's effective sample size).",
				"It accounts for weighting only, not clustering or other design effects, so with such designs the p-values come out too small.",
				overlayPairMultiComp,
				overlayPairNoEffect,
			},
		},
		overlayPairLetters,
	}

	interpOverlayTCell = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided Welch t-test p-value comparing the target's mean in that cell with the reference's.",
				overlayPlaceholderP,
				overlayCellMultiComp,
				overlayNoEffectSize,
			},
		},
	}

	interpOverlayZCell = []descriptor.Interpretation{
		{
			Field:  "cells.value",
			Shared: SharedPValue,
			Caveats: []string{
				"Each cell holds the two-sided z-test p-value comparing the target's mean in that cell with the reference's, read from the normal curve; with small cells it comes out too small.",
				overlayPlaceholderP,
				overlayCellMultiComp,
				overlayNoEffectSize,
			},
		},
	}

	interpOverlayTVsRef = []descriptor.Interpretation{
		{
			Field:  "summary.statistic",
			Shared: SharedPValue,
			Caveats: []string{
				"Despite the field name, each series entry's summary.statistic holds that group's two-sided Welch t-test p-value, not a t value; Pulse does not emit t.",
				overlayPlaceholderP,
				overlayGroupMultiComp,
				overlayNoEffectSize,
			},
		},
	}

	interpOverlayZVsRef = []descriptor.Interpretation{
		{
			Field:  "summary.statistic",
			Shared: SharedPValue,
			Caveats: []string{
				"Despite the field name, each series entry's summary.statistic holds that group's two-sided z-test p-value, not a z value; Pulse does not emit z.",
				"It is read from the normal curve, so with small groups it comes out too small.",
				overlayPlaceholderP,
				overlayGroupMultiComp,
				overlayNoEffectSize,
			},
		},
	}

	interpOverlayKSVsPop = []descriptor.Interpretation{
		{
			Field: "scalar",
			Means: "D, also in summary.statistic: the largest vertical gap between the subset's and the population's cumulative distributions, " +
				"from 0 (the same curve) to 1 (no overlap at all).",
			Caveats: []string{
				"Pulse rebuilds both curves from histograms or percentiles, not raw values, so D is measured only at bin edges or percentile points and can understate the true gap.",
				"D shows that the shapes differ, not how: compare the histograms to see whether it is the centre, the spread or the tails.",
			},
		},
		{
			Field: "summary.statistic",
			Means: "The same D as scalar.",
		},
		{
			Field:  "summary.p_value",
			Shared: SharedPValue,
			Caveats: []string{
				"With few rows the test has low power and misses real differences; with very many rows even trivial differences in shape give small p-values.",
				"It compares two observed distributions. It is not valid for testing against a named distribution with parameters estimated from the data, which needs the Lilliefors correction.",
				"With matching histograms it is R's ks.test p on the binned rows, each row placed at its bin: exact given the ties when the two binned row counts multiply to under 10,000, the large-sample form above that. Rows outside the histogram range are in neither sample.",
				"From percentiles alone no tie pattern survives, so it is the two-sided large-sample form at the full row counts in summary.parameters, even for small groups; TEST_KS on the raw rows gives the exact p.",
			},
		},
		{
			Field: "summary.parameters.n_subset",
			Means: "The number of rows behind the subset's numeric facet; the percentile path's p-value uses it, the histogram path counts the rows in the bins.",
		},
		{
			Field: "summary.parameters.n_pop",
			Means: "The number of rows behind the population's numeric summary; the other count the percentile path's p-value uses.",
			Caveats: []string{
				"When the subset is part of the population these rows include the subset's, so the two samples overlap: D shrinks and this count overstates the comparison sample, and the p-value comes out too large (conservative).",
			},
		},
	}
)

// --- Descriptive z-scores -----------------------------------------------

var (
	interpOverlayZScoreVsMargin = []descriptor.Interpretation{
		{
			Field: "cells.value",
			Means: "How far each cell sits from its row, column or grand margin figure, in standard deviations of the cell values across that slice " +
				"(dividing by the number of cells). 0 means the cell equals the margin figure.",
			Sign: zScoreSign,
			Caveats: []string{
				overlayZScoreNoBands,
				"The spread is that of the cells in the slice, not the sampling error of one cell, so a cell built from few rows can sit far out without being unusual.",
				"For counts or sums the margin is a total, so every cell sits far below it; the reading suits averages.",
			},
		},
	}

	interpOverlayZScoreVsTotal = []descriptor.Interpretation{
		{
			Field: "summary.statistic",
			Means: "In each series entry: how far the group's value sits from the average of all groups, in standard deviations of the group values " +
				"(dividing by the number of groups). 0 means the group equals that average.",
			Sign: zScoreSign,
			Caveats: []string{
				overlayZScoreNoBands,
				"With N groups no value can sit further than sqrt(N - 1) from 0 (Shiffler's 1988 bound, (N - 1)/sqrt(N), restated for the divide-by-N spread Pulse uses), so with 5 groups nothing passes 2; compare values within a layer, not against a fixed cut-off.",
				"The spread is between groups, not between rows within a group.",
			},
		},
	}

	interpOverlayZScoreVsRolling = []descriptor.Interpretation{
		{
			Field: "summary.statistic",
			Means: "In each series entry: how far the point sits from the mean of up to W points before it, in sample standard deviations of those points. " +
				"0 means the point equals its recent average.",
			Sign: zScoreSign,
			Caveats: []string{
				overlayZScoreNoBands,
				"A short window gives a jumpy spread, and a trend or seasonal pattern makes many points look unusual.",
				"Points stay empty (null) until min_periods prior points exist (by default the full window W); a smaller min_periods answers earlier from a partial window whose spread is very unstable, so treat those first values with caution.",
			},
		},
	}

	interpOverlayZScoreVsPop = []descriptor.Interpretation{
		{
			Field: "summary.statistic",
			Means: "In each series entry, for a categorical field: the category's share in the subset minus its share in the population, divided by the " +
				"standard deviation of the population's shares across categories. For a numeric field: a histogram bin's centre against the " +
				"population's mean, in population standard deviations.",
			Sign: zScoreSign,
			Caveats: []string{
				overlayZScoreNoBands,
				"For categories the divisor is the spread of shares across categories, not a standard error: it does not shrink as the subset grows, and it changes with how many categories there are.",
				"For a numeric field it says where each bin sits on the population's scale, not how the subset differs; use OVERLAY_KS_VS_POP for that.",
			},
		},
	}
)
