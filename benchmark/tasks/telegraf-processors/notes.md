# processors

Story: processors "simplified" their handling of absent/unusable input (ignored the `ok`/error, dropped a guard, reordered a removal), so a metric with nothing to act on gets blank values, bogus tags, lost fields or phantom metrics instead of passing through unchanged.

| file | change | hidden test |
|---|---|---|
| rename/rename.go | tag/field lookup ignores `ok`, adds empty dest | TestHiddenRename* |
| pivot/pivot.go | value field removed before tag presence checked | TestHiddenPivotMissingTagKeepsValueField |
| filepath/filepath.go | missing tag processed as "" (adds "." etc.) | TestHiddenFilepathMissingTagUnchanged |
| strings/strings.go | convertTag ignores `ok`, adds fn("") tag | TestHiddenStringsMissingTagUnchanged |
| s2geo/s2geo.go | `latOk \|\| lonOk` | TestHiddenS2GeoIncompleteCoordinates |
| split/split.go | empty-field metrics no longer skipped | TestHiddenSplitNoMatchingFieldsEmitsNothingExtra |
| scale/scale.go | conversion error ignored, non-numeric field scaled from 0 | TestHiddenScaleNonNumericFieldUnchanged |
| timestamp/timestamp.go | parse error ignored, field overwritten | TestHiddenTimestampUnparsableValueUnchanged |
| template/template.go | render errors logged but tag still added | TestHiddenTemplateFailingTemplateUnchanged |
| regex/converter.go | non-participating named group adds empty tag/field (tags and fields) | TestHiddenRegexUnmatchedOptionalGroupAddsNothing |
| port_name/port_name.go | missing protocol tag/field overrides default protocol | TestHiddenPortNameMissingProtocolUsesDefault |
| parser/parser.go | missing parse_tags tag parsed as "" (value parser yields phantom metric) | TestHiddenParserMissingTagIsSilentlySkipped |

Removed from existing tests: pivot_test.go table case "missing tag"; split/testcases/nomatches (whole dir) — both assert exactly the correct behaviour that was broken.

Fragile: port_name hidden test sets the package-global `services`. Several sites (regex, template, port_name, parser) are "unusable input" variants rather than literally absent tag.
