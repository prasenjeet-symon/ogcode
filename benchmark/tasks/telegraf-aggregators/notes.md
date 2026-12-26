Story: the "reset between periods" step was weakened in each aggregator so state from earlier periods leaks into later ones.

| file | function | change | hidden test |
|---|---|---|---|
| basicstats/basicstats.go | Reset | only allocates cache when nil | TestHiddenBasicStatsReset* |
| derivative/derivative.go | Reset | roll-over no longer moves first=last | TestHiddenDerivativeSecondPeriodStartsAtLastEvent |
| final/final.go | Push | emitted series no longer deleted from cache | TestHiddenFinal* |
| histogram/histogram.go | Reset | reset=true ignored when cumulative=true (default) | TestHiddenHistogramResetClearsCounts |
| merge/merge.go | Reset | no-op | TestHiddenMergeResetDiscardsMergedMetrics |
| minmax/minmax.go | Reset | only allocates when nil | TestHiddenMinMaxResetStartsNewPeriod |
| quantile/quantile.go | Reset | only allocates when nil | TestHiddenQuantileResetStartsNewPeriod |
| starlark/starlark.go | Reset | no longer calls script reset() | TestHiddenStarlarkResetRunsScript |
| valuecounter/valuecounter.go | Reset | only allocates when nil | TestHiddenValueCounterResetStartsNewPeriod |

Removed existing tests (they asserted period reset): basicstats TestBasicStatsDifferentPeriods, derivative TestCalculatesCorrectDerivativeOnTwoConsecutivePeriods, histogram TestHistogramWithReset, merge TestReset, minmax TestMinMaxDifferentPeriods, starlark TestReset and TestMinMaxDifferentPeriods, valuecounter TestWithReset.

Fragile: only 9 aggregator plugins exist, so spread is 9 files. Histogram and final tests use package-internal helpers.
