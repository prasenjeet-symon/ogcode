# serializers

Story: values a serializer's format cannot represent (strings in numeric formats, -Inf, empty tag values, negative counts, an unencodable metric in an events batch) must be dropped individually; ten serializer files regressed to emit or propagate them.

| file | change | hidden test |
|---|---|---|
| influx/influx.go | IsInf(v,0) -> IsInf(v,1): -Inf written | influx TestHiddenNegativeInfSkipped |
| json/json.go | same, plus deleted comment | json TestHiddenNegativeInfSkipped |
| graphite/graphite.go formatValue | same | graphite TestHiddenNegativeInfSkipped |
| carbon2/carbon2.go | string-skip removed | carbon2 TestHiddenStringFieldsSkipped |
| nowmetric/nowmetric.go | verifyValue + check removed | nowmetric TestHiddenStringFieldsSkipped |
| splunkmetric/splunkmetric.go verifyValue | string case removed | splunkmetric TestHiddenStringFieldsSkipped |
| wavefront/wavefront.go buildTags | empty-tag removal dropped | wavefront TestHiddenEmptyTagsOmitted |
| prometheusremotewrite/prometheusremotewrite.go | empty-tag skip removed | prw TestHiddenEmptyTagsOmitted |
| prometheus/convert.go SampleCount | negative checks removed (shared by prometheus and prw, one file) | prometheus TestHiddenSampleCountRejectsNegative |
| cloudevents/cloudevents.go batchEvents | skip-and-log replaced by returning the error | cloudevents TestHiddenBatchEventsSkipUnencodable |

Removed from existing tests: TestSerializeMetricString in carbon2, nowmetric, splunkmetric (they pin string skipping), and the table case "empty label string value" in prometheusremotewrite. Smallest failing units.

Fragile: task.md is vague about counts by design; prometheus/convert.go helper is shared by two plugins (single fix site).
