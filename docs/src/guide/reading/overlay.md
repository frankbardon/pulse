# Reading overlay results

How to read the figures each overlay kind this instance offers lays over its host. Each operator lists its output fields: what the value means, the labelled bands of a published convention where one applies, what its sign says, and the caveats to keep in mind.

## Overlays

<a id="op-overlay_chisq_col"></a>

### `OVERLAY_CHISQ_COL`

Chi-square test per crosstab column: checks whether each column's spread across the rows departs from the table's overall row mix. See its [catalog entry](../catalog/overlay.md#op-overlay_chisq_col).

#### `summary.statistic`

In each series entry (one per crosstab column): chi-square for that column's counts against the counts its column total would give at the table's overall row shares. 0 means the column's mix matches the overall mix; read the entry's p_value rather than the raw value.

**Caveats:**

- Chi-square grows with the counts and with the number of cells, so it does not measure how strongly the categories are associated; read the p-value for the test and the cell values (or TEST_CHISQ's Cramer's V on raw rows) for strength.
- The overall row shares include the column itself, so a column that holds most of the table pulls them toward itself and reads closer to 0.

#### `summary.p_value`

**Caveats:**

- Every column is a separate test and Pulse reports the p-values raw: with many columns some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.
- It comes from the chi-square approximation; Pulse warns once per column whose expected counts fall below 5. A column with a zero total gets no value (NaN).

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `summary.parameters.df`

In each series entry: degrees of freedom of the column's chi-square, rows - 1, the same for every column.

<a id="op-overlay_chisq_matrix"></a>

### `OVERLAY_CHISQ_MATRIX`

Chi-square test on a whole crosstab: checks whether the row and column categories are associated, with one p-value for the table. See its [catalog entry](../catalog/overlay.md#op-overlay_chisq_matrix).

#### `scalar`

The chi-square statistic for the whole crosstab, also in summary.statistic: the sum over cells of (observed - expected)^2 / expected, where expected is the count the row and column totals predict if the two fields were independent. 0 means the table matches that pattern exactly; how far above 0 is unusual depends on summary.parameters.df, so read summary.p_value rather than the raw value.

**Caveats:**

- Chi-square grows with the counts and with the number of cells, so it does not measure how strongly the categories are associated; read the p-value for the test and the cell values (or TEST_CHISQ's Cramer's V on raw rows) for strength.
- No continuity (Yates) correction is applied unless params.correct is set (a 2x2 host only).

#### `summary.statistic`

The same chi-square statistic as scalar.

#### `summary.p_value`

**Caveats:**

- It comes from the chi-square approximation, which is unreliable when expected counts fall below about 5; Pulse warns (PULSE_OVERLAY_EXPECTED_LOW) when they do.
- It is meaningful only when the cells count independent rows (AGG_COUNT); on sums or averages it is not a valid p-value.
- On a probability-weighted host the table is first scaled to its effective sample size (summary.parameters.n_eff): a first-order Kish approximation, not the Rao-Scott correction survey software applies.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `summary.parameters.df`

Degrees of freedom of the chi-square reference curve: (rows - 1) x (columns - 1) of the host crosstab.

**Caveats:**

- It reflects the table's shape, not its number of rows of data.
- A row or column whose total is 0 adds nothing to the statistic but still counts in df, which makes the p-value too large; drop empty rows and columns from the host first.

<a id="op-overlay_chisq_row"></a>

### `OVERLAY_CHISQ_ROW`

Chi-square test per crosstab row: checks whether each row's spread across the columns departs from the table's overall column mix. See its [catalog entry](../catalog/overlay.md#op-overlay_chisq_row).

#### `summary.statistic`

In each series entry (one per crosstab row): chi-square for that row's counts against the counts its row total would give at the table's overall column shares. 0 means the row's mix matches the overall mix; read the entry's p_value rather than the raw value.

**Caveats:**

- Chi-square grows with the counts and with the number of cells, so it does not measure how strongly the categories are associated; read the p-value for the test and the cell values (or TEST_CHISQ's Cramer's V on raw rows) for strength.
- The overall column shares include the row itself, so a row that holds most of the table pulls them toward itself and reads closer to 0.

#### `summary.p_value`

**Caveats:**

- Every row is a separate test and Pulse reports the p-values raw: with many rows some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.
- It comes from the chi-square approximation; Pulse warns once per row whose expected counts fall below 5. A row with a zero total gets no value (NaN).

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `summary.parameters.df`

In each series entry: degrees of freedom of the row's chi-square, columns - 1, the same for every row.

<a id="op-overlay_chisq_vs_pop"></a>

### `OVERLAY_CHISQ_VS_POP`

Chi-square goodness-of-fit test on a facet: checks whether a subset's category mix departs from a comparison population's mix. See its [catalog entry](../catalog/overlay.md#op-overlay_chisq_vs_pop).

#### `scalar`

The chi-square statistic, also in summary.statistic: the subset's category counts against the counts the population's shares predict at the subset's size, with the shares rescaled over the compared categories (population nulls are left out). 0 means the subset's mix matches the population's; read summary.p_value rather than the raw value.

**Caveats:**

- It grows with the subset's size, so a very big subset gives a big value for a slight shift in mix; OVERLAY_INDEX_VS_POP shows which categories moved and by how much.

#### `summary.statistic`

The same chi-square statistic as scalar.

#### `summary.p_value`

**Caveats:**

- The population's shares are treated as known and fixed; when the subset is a big part of the population the two overlap and the p-value is only approximate.
- With a single category there is nothing to compare and the p-value is NaN.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `summary.parameters.df`

Degrees of freedom: the number of compared categories, minus 1. The compared categories are the subset's facet values that the population also shows plus, when the subset's listing is complete, every population category the subset lacks, counted at 0.

**Caveats:**

- When discrete_top_k cuts the subset's listing (truncated_at above 0), a population category missing from it may still hold subset rows below the top K, so only the listed values are compared; a departure made of absent categories is then understated. Leave discrete_top_k unset to test every category.
- A subset category the population never shows is impossible under the population's mix, so it cannot be tested: it is left out of the statistic, the subset's total and df, and Pulse warns (PULSE_OVERLAY_REF_ZERO) once per such category. Read those warnings as departures in their own right.

<a id="op-overlay_chisq_vs_ref"></a>

### `OVERLAY_CHISQ_VS_REF`

Chi-square test in a Compose request: checks whether a target request's crosstab mix departs from the reference request's mix. See its [catalog entry](../catalog/overlay.md#op-overlay_chisq_vs_ref).

#### `scalar`

**Caveats:**

- On this kind the scalar holds the p-value (the same value as summary.p_value), not the chi-square; the chi-square is in summary.statistic.
- By default the reference mix is treated as fixed, so its own sampling uncertainty is ignored and with a small reference the p-value comes out too small; when the reference is itself a sample, set params.reference_kind to sample for the two-sample homogeneity test.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `summary.p_value`

**Caveats:**

- It is the same value as scalar; see that reading for why a small reference makes it too small.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `summary.statistic`

The chi-square statistic: the target's cell counts against the counts the reference's cell shares predict at the target's total. 0 means the two tables have the same mix; read the p-value rather than the raw value.

**Caveats:**

- Chi-square grows with the counts and with the number of cells, so it does not measure how strongly the categories are associated; read the p-value for the test and the cell values (or TEST_CHISQ's Cramer's V on raw rows) for strength.
- Cells the reference never shows (reference count 0) are left out of the statistic, the target's total and df, so the target is compared over the cells both share. Target counts in such a cell are impossible under the reference mix: Pulse warns (PULSE_OVERLAY_REF_ZERO) once per cell. Read those warnings as departures in their own right.
- Under params.reference_kind sample a row or column level one table lacks entirely is read as zero counts on that side, and summary.zero_read_levels lists those levels. A zero read this way pushes the statistic up: check the list before reading a small p-value as a difference in mix, since a filter or label binding that drops a level on one side looks the same.

#### `summary.parameters.df`

Degrees of freedom: the number of cells present in both requests with a positive reference count, minus 1.

**Caveats:**

- Because the reference shares are taken as fixed, df is cells - 1, not the (rows - 1) x (columns - 1) of a test that treats both tables as samples (TEST_CHISQ on stacked rows).

<a id="op-overlay_correspondence"></a>

### `OVERLAY_CORRESPONDENCE`

Correspondence analysis of a crosstab: a perceptual map placing rows and columns in a few dimensions so similar profiles sit close together. See its [catalog entry](../catalog/overlay.md#op-overlay_correspondence).

#### `summary.statistic`

In each series entry (one per dimension, dim_1 first): the dimension's principal inertia, the part of the table's association it accounts for. On the layer summary: the total inertia, the chi-square statistic divided by the grand total; 0 means rows and columns are independent.

**Caveats:**

- Inertia is scale-free: it does not grow with the sample size, so compare it across tables of different sizes, not the chi-square.

#### `summary.parameters.share`

In each series entry: the dimension's share of the total inertia (0 to 1); cumulative_share adds the dimensions before it.

**Caveats:**

- A map of the first two dimensions shows only their cumulative share of the table; a low share means much of the association is not on the map.

#### `parts.row_coordinates.cells.value`

Each row's position on a dimension (columns dim_1, dim_2, ...). Rows with similar profiles across the columns sit close together; a row far from the origin departs most from the average profile.

**Caveats:**

- The sign of a dimension is arbitrary: Pulse orients it so the column point that weighs most on it is positive; read which points share a side, not left or right.
- In the symmetric map (the default) rows and columns are both scaled by the dimension's singular value; the distance between a row and a column point is not directly interpretable there.

#### `parts.column_coordinates.cells.value`

Each column's position on a dimension, read like the row coordinates: columns with similar profiles across the rows sit close together.

**Caveats:**

- In a row_principal map the columns are standard coordinates (vertices the rows are pulled toward); in a column_principal map the rows are.

#### `parts.row_quality.summary.statistic`

In each series entry: how well the retained dimensions show the row (0 to 1) — the share of the row's distance from the average profile they capture. Near 1 the map shows the row faithfully.

**Caveats:**

- A row whose profile equals the average profile has no distance to show and gets no value (null).

#### `parts.column_quality.summary.statistic`

In each series entry: how well the retained dimensions show the column (0 to 1), read like the row quality.

#### `parts.row_contribution.cells.value`

The row's share (0 to 1) of a dimension's inertia; each dimension's row contributions sum to 1. The rows with the largest contributions are the ones that define the dimension.

#### `parts.column_contribution.cells.value`

The column's share (0 to 1) of a dimension's inertia; each dimension's column contributions sum to 1.

#### `parts.row_distance.cells.value`

How different two rows' profiles across the columns are (0 = identical mixes), each squared gap divided by the column's mass so rare columns count more. It is the full-table distance the map approximates; 0 on the diagonal.

**Caveats:**

- It ignores the row totals: two rows with the same mix are 0 apart however different their sizes.
- The map shows these distances only as well as the rows' quality allows; read this part, not the map, when the retained share is low.

#### `parts.column_distance.cells.value`

How different two columns' profiles across the rows are, read like the row distance, each squared gap divided by the row's mass.

<a id="op-overlay_fisher_exact_cell"></a>

### `OVERLAY_FISHER_EXACT_CELL`

Fisher's exact test for every crosstab cell: checks whether being in that row goes with being in that column more or less than expected. See its [catalog entry](../catalog/overlay.md#op-overlay_fisher_exact_cell).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided exact p-value of its own 2x2 table: this row versus the rest, by this column versus the rest.
- It does not say which way or how far the cell departs: compare the cell's count with what its row and column totals predict (or an OVERLAY_INDEX_VS_MARGIN layer) for direction and size.
- Every cell is a separate test and Pulse reports the p-values raw: with many cells some small ones turn up by luck, so before flagging cells adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_ks_vs_pop"></a>

### `OVERLAY_KS_VS_POP`

Kolmogorov-Smirnov test on a numeric facet: checks whether a subset's distribution departs from a comparison population's. See its [catalog entry](../catalog/overlay.md#op-overlay_ks_vs_pop).

#### `scalar`

D, also in summary.statistic: the largest vertical gap between the subset's and the population's cumulative distributions, from 0 (the same curve) to 1 (no overlap at all).

**Caveats:**

- Pulse rebuilds both curves from histograms or percentiles, not raw values, so D is measured only at bin edges or percentile points and can understate the true gap.
- D shows that the shapes differ, not how: compare the histograms to see whether it is the centre, the spread or the tails.

#### `summary.statistic`

The same D as scalar.

#### `summary.p_value`

**Caveats:**

- With few rows the test has low power and misses real differences; with very many rows even trivial differences in shape give small p-values.
- It compares two observed distributions. It is not valid for testing against a named distribution with parameters estimated from the data, which needs the Lilliefors correction.
- With matching histograms it is R's ks.test p on the binned rows, each row placed at its bin: exact given the ties when the two binned row counts multiply to under 10,000, the large-sample form above that. Rows outside the histogram range are in neither sample.
- From percentiles alone no tie pattern survives, so it is the two-sided large-sample form at the full row counts in summary.parameters, even for small groups; TEST_KS on the raw rows gives the exact p.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `summary.parameters.n_subset`

The number of rows behind the subset's numeric facet; the percentile path's p-value uses it, the histogram path counts the rows in the bins.

#### `summary.parameters.n_pop`

The number of rows behind the population's numeric summary; the other count the percentile path's p-value uses.

**Caveats:**

- When the subset is part of the population these rows include the subset's, so the two samples overlap: D shrinks and this count overstates the comparison sample, and the p-value comes out too large (conservative).

<a id="op-overlay_markov"></a>

### `OVERLAY_MARKOV`

Markov chain of a from-state by to-state crosstab: transition probabilities, n-step projections, steady state and time to absorption. See its [catalog entry](../catalog/overlay.md#op-overlay_markov).

#### `cells.value`

The probability (0 to 1) of moving from the row's state to the column's state in one period; each row adds up to 1. The step_&lt;n&gt; parts read the same way over n periods.

**Caveats:**

- A row built from few moves gives noisy probabilities, and every projection compounds that noise.

#### `parts.steady_state.summary.statistic`

In each series entry: the share of the population that would sit in the state in the long run if the switching probabilities never change; the shares add up to 1.

**Caveats:**

- It is a what-if, not a forecast: it assumes today's switching behaviour holds forever, and it is absent when the chain has no single long-run mix.

#### `parts.absorption_time.summary.statistic`

In each series entry: the expected number of periods a member starting in the state takes to first reach one of the absorbing states (for example churned).

**Caveats:**

- null means the state can wander into a group of states it never leaves without reaching an absorbing one, so the expected time is infinite.

#### `summary.parameters.classes`

The number of communicating classes: groups of states that can all reach one another. 1 means every state can reach every other; more (an absorbing churned state is its own class) means there is no single long-run mix, so steady_state is absent.

<a id="op-overlay_matrix_group_summary"></a>

### `OVERLAY_MATRIX_GROUP_SUMMARY`

Summarize a grouped matrix across its groups: each cell's mean, minimum, maximum and range, and how many groups fed it. See its [catalog entry](../catalog/overlay.md#op-overlay_matrix_group_summary).

#### `cells.value`

The cell's average across the groups: each group's matrix value for the pair, averaged with every group counting once.

**Caveats:**

- Read it beside parts.range: a mean over groups that disagree hides that disagreement.

#### `parts.range.cells.value`

How far apart the groups sit on the cell: the largest group value minus the smallest (0 when one group fed it).

#### `parts.n_groups.cells.value`

How many groups had a defined value for the cell; null cells elsewhere in the layer have 0 here.

<a id="op-overlay_pairwise_probit_t"></a>

### `OVERLAY_PAIRWISE_PROBIT_T`

Pairwise t-tests on probit-transformed shares between rows (or columns) of one crosstab, matching a convention some survey tools use. See its [catalog entry](../catalog/overlay.md#op-overlay_pairwise_probit_t).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided p-value for one pair, from a t curve on n_i + n_j - 2 degrees of freedom after a probit transform of each share; it is absent when a leg is unreadable or the test is degenerate.
- The probit simplification differs from the textbook two-proportion test (OVERLAY_PAIRWISE_PROP_Z), so the two give different p-values for the same cells.
- Its standard error is the convention sqrt(1/n_i + 1/n_j), not the spread a probit-scale share actually has, so the p-value is a market-research convention rather than a calibrated test; Pulse reproduces that formula exactly, and no standard statistics package offers it as a test.
- Every cell is one pair at one level of the other axis, and Pulse reports the p-values raw: with many pairs some small ones turn up by luck, so before flagging pairs adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.
- The layer does not report an effect size: read the two cell values for how big each gap is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `parts.letters.cells.value`

Significance letters for this host cell: its column's (or row's) letter, and in above the letters of the same-group columns it is significantly higher than here.

**Caveats:**

- Significant means significant_adjusted when a multiplicity correction ran on the layer, else a raw p below 0.05 (or params.letters.alpha); higher lists every column this one beats, significant or not.
- Letters compare only within one group (a pair_along_dim bucket), restart at A in each, and a column with nothing to compare to (the implicit Total) gets none.
- A letter says a gap is unlikely to be chance, not that it is large: read the cell values for size.

<a id="op-overlay_pairwise_prop_z"></a>

### `OVERLAY_PAIRWISE_PROP_Z`

Two-proportion z-tests between every pair of rows (or columns) of one crosstab, per column (or row): which segments differ in share? See its [catalog entry](../catalog/overlay.md#op-overlay_pairwise_prop_z).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided pooled two-proportion z-test p-value for one pair of rows (or columns), named by the pair-axis key; it is absent when a leg is unreadable or the test is degenerate.
- Every cell is one pair at one level of the other axis, and Pulse reports the p-values raw: with many pairs some small ones turn up by luck, so before flagging pairs adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.
- The normal approximation needs roughly 10 successes and 10 failures per leg, and an n_source or p_source that does not match the cell values skips pairs.
- The layer does not report an effect size: read the two cell values for how big each gap is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `parts.letters.cells.value`

Significance letters for this host cell: its column's (or row's) letter, and in above the letters of the same-group columns it is significantly higher than here.

**Caveats:**

- Significant means significant_adjusted when a multiplicity correction ran on the layer, else a raw p below 0.05 (or params.letters.alpha); higher lists every column this one beats, significant or not.
- Letters compare only within one group (a pair_along_dim bucket), restart at A in each, and a column with nothing to compare to (the implicit Total) gets none.
- A letter says a gap is unlikely to be chance, not that it is large: read the cell values for size.

<a id="op-overlay_pairwise_two_means_z"></a>

### `OVERLAY_PAIRWISE_TWO_MEANS_Z`

Large-sample z-tests between every pair of rows (or columns) of one crosstab of averages: which segments differ in mean? See its [catalog entry](../catalog/overlay.md#op-overlay_pairwise_two_means_z).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided z-test p-value for one pair of means, read from the normal curve; it is absent when a leg is unreadable or the test is degenerate.
- With small cells the normal curve gives p-values that are too small; OVERLAY_PAIRWISE_WELCH_T is the safer reading there.
- Every cell is one pair at one level of the other axis, and Pulse reports the p-values raw: with many pairs some small ones turn up by luck, so before flagging pairs adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.
- The layer does not report an effect size: read the two cell values for how big each gap is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `parts.letters.cells.value`

Significance letters for this host cell: its column's (or row's) letter, and in above the letters of the same-group columns it is significantly higher than here.

**Caveats:**

- Significant means significant_adjusted when a multiplicity correction ran on the layer, else a raw p below 0.05 (or params.letters.alpha); higher lists every column this one beats, significant or not.
- Letters compare only within one group (a pair_along_dim bucket), restart at A in each, and a column with nothing to compare to (the implicit Total) gets none.
- A letter says a gap is unlikely to be chance, not that it is large: read the cell values for size.

<a id="op-overlay_pairwise_weighted_two_means_z"></a>

### `OVERLAY_PAIRWISE_WEIGHTED_TWO_MEANS_Z`

Large-sample z-tests between every pair of rows (or columns) of one crosstab of weighted averages, with a sample-size basis you choose. See its [catalog entry](../catalog/overlay.md#op-overlay_pairwise_weighted_two_means_z).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided z-test p-value for one pair of weighted means; params.n_basis sets the sample size (sum of weights, or Kish's effective sample size).
- It accounts for weighting only, not clustering or other design effects, so with such designs the p-values come out too small.
- Every cell is one pair at one level of the other axis, and Pulse reports the p-values raw: with many pairs some small ones turn up by luck, so before flagging pairs adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.
- The layer does not report an effect size: read the two cell values for how big each gap is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `parts.letters.cells.value`

Significance letters for this host cell: its column's (or row's) letter, and in above the letters of the same-group columns it is significantly higher than here.

**Caveats:**

- Significant means significant_adjusted when a multiplicity correction ran on the layer, else a raw p below 0.05 (or params.letters.alpha); higher lists every column this one beats, significant or not.
- Letters compare only within one group (a pair_along_dim bucket), restart at A in each, and a column with nothing to compare to (the implicit Total) gets none.
- A letter says a gap is unlikely to be chance, not that it is large: read the cell values for size.

<a id="op-overlay_pairwise_welch_t"></a>

### `OVERLAY_PAIRWISE_WELCH_T`

Welch t-tests between every pair of rows (or columns) of one crosstab of averages: which segments differ in mean? See its [catalog entry](../catalog/overlay.md#op-overlay_pairwise_welch_t).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided Welch t-test p-value for one pair of means, with Welch-Satterthwaite degrees of freedom; it is absent when a leg is unreadable or the test is degenerate.
- Each mean should be roughly normal: safe for big cells, risky for small skewed ones.
- Every cell is one pair at one level of the other axis, and Pulse reports the p-values raw: with many pairs some small ones turn up by luck, so before flagging pairs adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.
- The layer does not report an effect size: read the two cell values for how big each gap is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `parts.letters.cells.value`

Significance letters for this host cell: its column's (or row's) letter, and in above the letters of the same-group columns it is significantly higher than here.

**Caveats:**

- Significant means significant_adjusted when a multiplicity correction ran on the layer, else a raw p below 0.05 (or params.letters.alpha); higher lists every column this one beats, significant or not.
- Letters compare only within one group (a pair_along_dim bucket), restart at A in each, and a column with nothing to compare to (the implicit Total) gets none.
- A letter says a gap is unlikely to be chance, not that it is large: read the cell values for size.

<a id="op-overlay_prop_z_cell"></a>

### `OVERLAY_PROP_Z_CELL`

Two-proportion z-test for every crosstab cell in a Compose request: does the target's share in that cell differ from the reference's? See its [catalog entry](../catalog/overlay.md#op-overlay_prop_z_cell).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided p-value comparing the target's share (cell / row total) with the reference's share in the same cell.
- A cell whose row total is missing or zero on either side is NaN, with a warning (PULSE_OVERLAY_REF_ZERO): it gets no test.
- The normal approximation needs roughly 10 successes and 10 failures on each side; with fewer the p-value is unreliable.
- Every cell is a separate test and Pulse reports the p-values raw: with many cells some small ones turn up by luck, so before flagging cells adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.
- The layer does not report an effect size: read the gap itself (for example OVERLAY_DELTA_VS_REF) for how big a difference is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_prop_z_panel"></a>

### `OVERLAY_PROP_Z_PANEL`

Two-proportion z-tests between every pair of requests in a Compose panel, for each crosstab cell: which waves or markets differ in share? See its [catalog entry](../catalog/overlay.md#op-overlay_prop_z_panel).

#### `cells.value`

**Caveats:**

- Each cell holds a list of two-sided p-values, one per pair of requests, in upper-triangle order with the reference at index 0: (0,1), (0,2), ..., (1,2), ...; M requests give M(M-1)/2 entries.
- The number of tests is cells times pairs, so it grows fast: with many cells and pairs some small p-values turn up by luck. Pulse reports them raw; to adjust for multiple comparisons set multiplicity on the overlay, which adds payload.p_adjusted (every list entry joins the family).
- The normal approximation needs roughly 10 successes and 10 failures per side.
- A pair involving a slot whose row margin is missing or zero is NaN, with a warning: it gets no test.
- The layer does not report an effect size: compare the slots' cell shares (cell / row total) for how big each gap is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_prop_z_vs_prior"></a>

### `OVERLAY_PROP_Z_VS_PRIOR`

Two-proportion z-test of each period's share against the period before it: did awareness (or any yes/no share) change since last wave? See its [catalog entry](../catalog/overlay.md#op-overlay_prop_z_vs_prior).

#### `summary.statistic`

In each series entry (one per period): the two-proportion z statistic of this period minus the period before it, in standard errors. Null on the first period and on a test that could not be computed; read the entry's p_value for the test.

**Sign:**

- `+`: this period is higher than the one before
- `-`: this period is lower than the one before

**Caveats:**

- The two periods must be separate, independent samples of people. When the same respondents answer in both periods (a panel), the test is wrong: their answers are linked, and the p-value is then usually too large. Pulse cannot detect this.

#### `summary.p_value`

**Caveats:**

- Every period after the first is a separate test and Pulse reports the p-values raw: with many periods some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.
- The first period has no p-value. The layer does not report an effect size: read OVERLAY_DELTA_VS_PRIOR for how big each change is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_rake"></a>

### `OVERLAY_RAKE`

Rake a crosstab to known row and column totals: the fitted table, per-cell adjustment factors and whether the fit converged. See its [catalog entry](../catalog/overlay.md#op-overlay_rake).

#### `cells.value`

The raked count for the cell: the table rescaled so its row and column totals match the targets while keeping its internal pattern.

**Caveats:**

- Read it only when summary.parameters.converged is 1; otherwise the margins are still off their targets.

#### `parts.factors.cells.value`

How much the cell was scaled: the raked count over the observed one (above 1 = scaled up). null where the observed cell was 0, which stays 0.

**Caveats:**

- Very large or very small factors mean the targets sit far from the sample, and the raked cells lean heavily on few records.

#### `summary.parameters.converged`

1 when every fitted margin is within the tolerance of its target, 0 when the fit stopped at max_iter first (the table still ships, with a warning).

#### `summary.parameters.residual`

The largest relative gap left between a fitted margin and its target (0.01 = 1%).

<a id="op-overlay_retention"></a>

### `OVERLAY_RETENTION`

Retention rates of a from-state by to-state crosstab: for each starting state, the share that stayed, switched or churned. See its [catalog entry](../catalog/overlay.md#op-overlay_retention).

#### `summary.statistic`

In each series entry: the stay rate, the share (0 to 1) of the starting state's units that were still in the same state at the end.

**Caveats:**

- null when the starting state's row total is 0: there is no one to retain, so the rate is undefined, not 0.
- A starting state with few units gives a noisy rate; read it beside summary.parameters.from_total.

#### `summary.parameters.switch`

The switch rate: the share (0 to 1) of the starting state's units that ended in another state other than a named absorbing one. In each entry it is that state's rate; on the layer it pools every reported state.

#### `summary.parameters.churn`

The churn rate, present only with params.absorbing: the share (0 to 1) of the starting state's units that ended in a named absorbing state; stay, switch and churn add up to 1.

#### `summary.parameters.from_total`

In each series entry: the starting state's row total, the number of units (or, on a weighted host, the sum of weights) the rates divide by.

<a id="op-overlay_std_residual"></a>

### `OVERLAY_STD_RESIDUAL`

Adjusted residual for every crosstab cell: how far its count sits above or below what its row and column totals predict. See its [catalog entry](../catalog/overlay.md#op-overlay_std_residual).

#### `cells.value`

The cell's adjusted standardized residual: (observed - expected) divided by its standard error, where expected is the count the row and column totals predict if the two fields were independent. Under independence it is about standard normal, so a value beyond plus or minus 1.96 is unusual at the 5% level; the cells with the largest absolute values are the ones driving the table's chi-square.

**Sign:**

- `+`: the cell holds more cases than its row and column totals predict
- `-`: the cell holds fewer cases than its row and column totals predict

**Caveats:**

- A cell whose expected count is 0 (an empty row or column) has no residual and is null.
- It is meaningful only when the cells count independent rows (AGG_COUNT); on sums or averages it is not a valid residual.
- On a probability-weighted host the table is first scaled to its effective sample size (summary.parameters.n_eff): a first-order Kish approximation, not the Rao-Scott correction.

#### `parts.expected.cells.value`

The count the cell would hold if the row and column fields were independent: its row total times its column total, divided by the grand total.

**Caveats:**

- On a probability-weighted host it is on the effective-sample-size scale, not the weighted-total scale.

#### `parts.p.cells.value`

**Caveats:**

- Each cell holds the two-sided normal p-value of its own residual; it says how surprising the departure is, the residual says which way.
- It comes from a normal approximation that weakens when expected counts fall below about 5; Pulse warns (PULSE_OVERLAY_EXPECTED_LOW) when they do.
- Every cell is a separate test and Pulse reports the p-values raw: with many cells some small ones turn up by luck, so before flagging cells adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_symmetry"></a>

### `OVERLAY_SYMMETRY`

Test of symmetry on a before-by-after crosstab of the same units: are moves between two states as common one way as back? See its [catalog entry](../catalog/overlay.md#op-overlay_symmetry).

#### `scalar`

The symmetry chi-square, also in summary.statistic: over every pair of states, the squared gap between moves one way and moves back, divided by all moves between the two. 0 means every pair moved both ways equally; read summary.p_value rather than the raw value.

**Caveats:**

- null means nobody changed state (every pair is empty), so there is nothing to test.
- It does not say which pair is lopsided or in which direction: compare each cell with its mirror cell across the diagonal.
- With params.exact on a 2x2 it is instead n_12, the moves from the first state to the second (summary.parameters.exact is 1); on a larger table it stays the chi-square.

#### `summary.statistic`

The same figure as scalar: the symmetry chi-square, or n_12 under params.exact on a 2x2.

#### `summary.p_value`

**Caveats:**

- It comes from the chi-square approximation, which is unreliable when a pair of states has fewer than about 10 moves; Pulse warns (PULSE_OVERLAY_EXPECTED_LOW) when one does. Set params.exact for an exact p on small counts, on any table size.
- It is meaningful only when each cell counts units seen twice (AGG_COUNT of paired before and after answers); on independent samples use OVERLAY_CHISQ_MATRIX.
- On a probability-weighted host the table is first scaled to its effective sample size (summary.parameters.n_eff): a first-order Kish approximation, not a design-based correction.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

#### `summary.parameters.df`

Degrees of freedom: the number of pairs of states with at least one move between them (k(k - 1) / 2 for k states when none is empty).

#### `summary.parameters.states`

How many states the test compared: the row and column keys together, matched by key.

#### `summary.parameters.discordant`

How many units changed state: every count off the diagonal. The test reads only these; units that stayed put do not count.

#### `summary.parameters.pairs_dropped`

How many pairs of states had no move either way: they carry no information and leave the test, lowering df.

#### `summary.parameters.continuity_corrected`

1 when the 2x2 continuity correction was applied (it shrinks the gap between the two off-diagonal counts by 1, making the test more cautious), 0 otherwise.

#### `summary.parameters.exact`

1 when the p-value is exact (params.exact): the binomial McNemar test on a 2x2, the exact Bowker test on a larger table. No chi-square approximation, so it holds on small counts; df is then absent.

#### `summary.parameters.odds_ratio`

Under params.exact, the discordant odds ratio n_12 / n_21: moves from the first state to the second per move back. 1 means switching is balanced; above 1 more units moved to the second state, below 1 more moved back.

**Caveats:**

- null when nobody changed state, and when every move went from the first state to the second (n_21 is 0: the ratio is unbounded).
- It is absent without params.exact; read it beside its interval, which is wide when few units changed state.

#### `summary.parameters.odds_ratio_ci_lower`

Lower end of the exact confidence interval (at conf_level) for the odds ratio: the exact binomial interval for n_12 out of the units that changed state, turned into odds. 0 when n_12 is 0.

#### `summary.parameters.odds_ratio_ci_upper`

Upper end of the exact confidence interval (at conf_level) for the odds ratio; null when n_21 is 0 (unbounded). An interval that spans 1 is compatible with balanced switching.

#### `summary.parameters.conf_level`

Under params.exact, the coverage the odds-ratio interval was built at (params.conf_level, 0.95 by default).

<a id="op-overlay_t_cell"></a>

### `OVERLAY_T_CELL`

Welch t-test for every crosstab cell in a Compose request: does the target's mean in that cell differ from the reference's? See its [catalog entry](../catalog/overlay.md#op-overlay_t_cell).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided Welch t-test p-value comparing the target's mean in that cell with the reference's.
- Without a mean and a variance in the components (AGG_WELFORD or another moment-carrying measure) the overlay needs the variance and sample-size params, and is refused without them; the p-value then describes those values, not each cell's own spread.
- Every cell is a separate test and Pulse reports the p-values raw: with many cells some small ones turn up by luck, so before flagging cells adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.
- The layer does not report an effect size: read the gap itself (for example OVERLAY_DELTA_VS_REF) for how big a difference is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_t_vs_prior"></a>

### `OVERLAY_T_VS_PRIOR`

Welch t-test of each period against the period before it: did the average really change from the last wave, or is it noise? See its [catalog entry](../catalog/overlay.md#op-overlay_t_vs_prior).

#### `summary.statistic`

In each series entry (one per period): the Welch t statistic of this period minus the period before it, in standard errors. Null on the first period and on a test that could not be computed; read the entry's p_value for the test.

**Sign:**

- `+`: this period is higher than the one before
- `-`: this period is lower than the one before

**Caveats:**

- The two periods must be separate, independent samples of people. When the same respondents answer in both periods (a panel), the test is wrong: their answers are linked, and the p-value is then usually too large. Pulse cannot detect this.

#### `summary.p_value`

**Caveats:**

- Every period after the first is a separate test and Pulse reports the p-values raw: with many periods some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.
- The first period has no p-value. The layer does not report an effect size: read OVERLAY_DELTA_VS_PRIOR for how big each change is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_t_vs_ref"></a>

### `OVERLAY_T_VS_REF`

Welch t-test for every group of a grouped result in a Compose request: does the target's mean differ from the reference's? See its [catalog entry](../catalog/overlay.md#op-overlay_t_vs_ref).

#### `summary.statistic`

**Caveats:**

- Despite the field name, each series entry's summary.statistic holds that group's two-sided Welch t-test p-value, not a t value; Pulse does not emit t.
- Without a mean and a variance in the components (AGG_WELFORD or another moment-carrying measure) the overlay needs the variance and sample-size params, and is refused without them; the p-value then describes those values, not each cell's own spread.
- Every group is a separate test and Pulse reports the p-values raw: with many groups some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.
- The layer does not report an effect size: read the gap itself (for example OVERLAY_DELTA_VS_REF) for how big a difference is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_zscore_vs_margin"></a>

### `OVERLAY_ZSCORE_VS_MARGIN`

Each crosstab cell's gap from its row, column or grand margin, in standard deviations of the cells in that slice: which cells stand out? See its [catalog entry](../catalog/overlay.md#op-overlay_zscore_vs_margin).

#### `cells.value`

How far each cell sits from its row, column or grand margin figure, in standard deviations of the cell values across that slice (dividing by the number of cells). 0 means the cell equals the margin figure.

**Sign:**

- `+`: the value sits above its centre
- `-`: the value sits below its centre

**Caveats:**

- There are no sourced bands for reading this z-score: the familiar 1.96 / 2.58 cut-offs are critical values of a test statistic built from a standard error, and this value is built from a spread of values instead, so it has no p-value behind it.
- The spread is that of the cells in the slice, not the sampling error of one cell, so a cell built from few rows can sit far out without being unusual.
- For counts or sums the margin is a total, so every cell sits far below it; the reading suits averages.

<a id="op-overlay_zscore_vs_pop"></a>

### `OVERLAY_ZSCORE_VS_POP`

Puts each category's share gap with a comparison population on a z-score scale; for numeric bins it says nothing about the subset. See its [catalog entry](../catalog/overlay.md#op-overlay_zscore_vs_pop).

#### `summary.statistic`

In each series entry, for a categorical field: the category's share in the subset minus its share in the population, divided by the standard deviation of the population's shares across categories. For a numeric field: a histogram bin's centre against the population's mean, in population standard deviations.

**Sign:**

- `+`: the value sits above its centre
- `-`: the value sits below its centre

**Caveats:**

- There are no sourced bands for reading this z-score: the familiar 1.96 / 2.58 cut-offs are critical values of a test statistic built from a standard error, and this value is built from a spread of values instead, so it has no p-value behind it.
- For categories the divisor is the spread of shares across categories, not a standard error: it does not shrink as the subset grows, and it changes with how many categories there are.
- For a numeric field it says where each bin sits on the population's scale, not how the subset differs; use OVERLAY_KS_VS_POP for that.

<a id="op-overlay_zscore_vs_rolling"></a>

### `OVERLAY_ZSCORE_VS_ROLLING`

How many standard deviations each point sits from the rolling mean of the previous W points: a simple flag for unusual periods. See its [catalog entry](../catalog/overlay.md#op-overlay_zscore_vs_rolling).

#### `summary.statistic`

In each series entry: how far the point sits from the mean of up to W points before it, in sample standard deviations of those points. 0 means the point equals its recent average.

**Sign:**

- `+`: the value sits above its centre
- `-`: the value sits below its centre

**Caveats:**

- There are no sourced bands for reading this z-score: the familiar 1.96 / 2.58 cut-offs are critical values of a test statistic built from a standard error, and this value is built from a spread of values instead, so it has no p-value behind it.
- A short window gives a jumpy spread, and a trend or seasonal pattern makes many points look unusual.
- Points stay empty (null) until min_periods prior points exist (by default the full window W); a smaller min_periods answers earlier from a partial window whose spread is very unstable, so treat those first values with caution.

<a id="op-overlay_zscore_vs_total"></a>

### `OVERLAY_ZSCORE_VS_TOTAL`

How many standard deviations each group's value sits from the average of all groups on a grouped result: which groups stand out? See its [catalog entry](../catalog/overlay.md#op-overlay_zscore_vs_total).

#### `summary.statistic`

In each series entry: how far the group's value sits from the average of all groups, in standard deviations of the group values (dividing by the number of groups). 0 means the group equals that average.

**Sign:**

- `+`: the value sits above its centre
- `-`: the value sits below its centre

**Caveats:**

- There are no sourced bands for reading this z-score: the familiar 1.96 / 2.58 cut-offs are critical values of a test statistic built from a standard error, and this value is built from a spread of values instead, so it has no p-value behind it.
- With N groups no value can sit further than sqrt(N - 1) from 0 (Shiffler's 1988 bound, (N - 1)/sqrt(N), restated for the divide-by-N spread Pulse uses), so with 5 groups nothing passes 2; compare values within a layer, not against a fixed cut-off.
- The spread is between groups, not between rows within a group.

<a id="op-overlay_z_cell"></a>

### `OVERLAY_Z_CELL`

Large-sample z-test for every crosstab cell in a Compose request: does the target's mean in that cell differ from the reference's? See its [catalog entry](../catalog/overlay.md#op-overlay_z_cell).

#### `cells.value`

**Caveats:**

- Each cell holds the two-sided z-test p-value comparing the target's mean in that cell with the reference's, read from the normal curve; with small cells it comes out too small.
- Without a mean and a variance in the components (AGG_WELFORD or another moment-carrying measure) the overlay needs the variance and sample-size params, and is refused without them; the p-value then describes those values, not each cell's own spread.
- Every cell is a separate test and Pulse reports the p-values raw: with many cells some small ones turn up by luck, so before flagging cells adjust for multiple comparisons: set multiplicity on the overlay and read payload.p_adjusted.
- The layer does not report an effect size: read the gap itself (for example OVERLAY_DELTA_VS_REF) for how big a difference is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_z_vs_prior"></a>

### `OVERLAY_Z_VS_PRIOR`

Large-sample z-test of each period's mean against the period before it: did the average change from the last wave? See its [catalog entry](../catalog/overlay.md#op-overlay_z_vs_prior).

#### `summary.statistic`

In each series entry (one per period): the z statistic of this period minus the period before it, in standard errors. Null on the first period and on a test that could not be computed; read the entry's p_value for the test.

**Sign:**

- `+`: this period is higher than the one before
- `-`: this period is lower than the one before

**Caveats:**

- The two periods must be separate, independent samples of people. When the same respondents answer in both periods (a panel), the test is wrong: their answers are linked, and the p-value is then usually too large. Pulse cannot detect this.

#### `summary.p_value`

**Caveats:**

- Every period after the first is a separate test and Pulse reports the p-values raw: with many periods some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.
- The first period has no p-value. The layer does not report an effect size: read OVERLAY_DELTA_VS_PRIOR for how big each change is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).

<a id="op-overlay_z_vs_ref"></a>

### `OVERLAY_Z_VS_REF`

Large-sample z-test for every group of a grouped result in a Compose request: does the target's mean differ from the reference's? See its [catalog entry](../catalog/overlay.md#op-overlay_z_vs_ref).

#### `summary.statistic`

**Caveats:**

- Despite the field name, each series entry's summary.statistic holds that group's two-sided z-test p-value, not a z value; Pulse does not emit z.
- It is read from the normal curve, so with small groups it comes out too small.
- Without a mean and a variance in the components (AGG_WELFORD or another moment-carrying measure) the overlay needs the variance and sample-size params, and is refused without them; the p-value then describes those values, not each cell's own spread.
- Every group is a separate test and Pulse reports the p-values raw: with many groups some small ones turn up by luck, so adjust for multiple comparisons: set multiplicity on the overlay and read summary.p_adjusted.
- The layer does not report an effect size: read the gap itself (for example OVERLAY_DELTA_VS_REF) for how big a difference is.

Follows the shared reading: see [Reading a p-value](test.md#shared-p-value).
