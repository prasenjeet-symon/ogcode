# core-config

Story: the configuration loader started treating environment variables that are defined but empty as undefined (an "if value != empty" simplification of a presence check). This breaks strict-mode `${VAR}` / `$VAR` / `${VAR-default}` / `${VAR?err}` / `${VAR+alt}` substitution, and makes the remote-config fetcher skip an empty controller token and send the InfluxDB token instead.

| file | function | what changed | pinned by |
|---|---|---|---|
| config/envvar.go | substituteEnvironmentStrict (mapping closure) | `v, ok := envMap[k]` presence check became `return v, v != ""` | TestHiddenEnvEmptyButSetBraced, ...Unbraced, ...NoDefaultWhenSet, ...SatisfiesRequired, ...Alternative |
| config/config.go | fetchConfig | `os.LookupEnv(...); exists` became `os.Getenv(...) != ""` for both token variables | TestHiddenRemoteConfigEmptyControllerToken |

TestHiddenRemoteConfigControllerTokenPrecedence is a sanity test (passes on both trees).

Removed from existing tests: nothing. The non-strict substitution path was deliberately left intact because internal_test.go covers "empty but set" there; the strict path has no such case.

Cross-effects: ran `go test -short -count=1 ./config ./agent ./models ./cmd/telegraf` on the broken tree (hidden tests removed): all ok. No test outside config/ sets an empty env var, and the only other users of LoadConfigFile (migrations, cmd_config) load local files. cmd/telegraf/telegraf.go keeps the correct LookupEnv precedence for the same two variables (outside territory), which a solver may use as a hint.

Fragile: the remote-config test asserts only that the InfluxDB token is not sent (no "Token ..." header), so a fix that omits the header when the controller variable is empty also passes.
