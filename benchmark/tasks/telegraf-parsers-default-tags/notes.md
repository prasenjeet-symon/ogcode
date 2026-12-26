Story: parsers' default tags now win over a same-named tag parsed from the data (guards removed, or defaults applied after parsed tags instead of before).

| file | change | hidden test |
|---|---|---|
| logfmt/parser.go | applyDefaultTags guard removed | TestHiddenLogfmtParsedTagBeatsDefault |
| influx/parser.go | applyDefaultTagsSingle guard removed | TestHiddenInfluxParsedTagBeatsDefault |
| influx/influx_upstream/parser.go | same | TestHiddenInfluxUpstreamParsedTagBeatsDefault |
| dropwizard/parser.go | default-tag guard removed | TestHiddenDropwizardParsedTagBeatsDefault |
| graphite/parser.go | guard removed in both ParseLine path and ApplyTemplate (one file) | TestHiddenGraphite*  (2) |
| collectd/parser.go | guard removed | TestHiddenCollectdParsedTagBeatsDefault |
| json/parser.go | defaults applied after tag_keys | TestHiddenJSONParsedTagBeatsDefault |
| grok/parser.go | defaults applied after pattern tags | TestHiddenGrokParsedTagBeatsDefault |
| avro/parser.go | defaults applied after avro_tags | TestHiddenAvroParsedTagBeatsDefault |
| opentsdb/parser.go | defaults applied after line tags | TestHiddenOpenTSDBParsedTagBeatsDefault |
| prometheus/common.go | defaults applied after labels (v1 and v2 share helper within this one file) | TestHiddenPrometheusParsedLabelBeatsDefault |
| openmetrics/parser.go | same | TestHiddenOpenMetricsParsedLabelBeatsDefault |
| prometheusremotewrite/metric_v1.go | defaults after labels | TestHiddenPromRemoteWriteV1... |
| prometheusremotewrite/metric_v2.go | defaults after labels | TestHiddenPromRemoteWriteV2... |
| parquet/parser.go | defaults added after tag columns | TestHiddenParquetTagColumnBeatsDefault |

Only 15 source files (14 dirs), short of 18: xpath, wavefront, json_v2, form_urlencoded already let defaults win in pristine, csv is governed by the tag_overwrite option, value/binary/nagios have no collision case.

Removed from existing tests (they asserted the correct behaviour): graphite TestParseDefaultTags, TestParseDefaultTemplateTags, TestParseDefaultTemplateTagsOverridGlobal, TestParseTemplateWhitespace; json TestParseValidJSONDefaultTagsOverride; prometheus testcases/default_tags directory.

Fragile: parquet hidden test reads existing testcases/dense/input.parquet.
