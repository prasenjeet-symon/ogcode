Story: secret-store resolvers stopped reporting their secrets as dynamic (always false), so rotating tokens / opted-in secrets are resolved once and never refreshed.

| file | function | change | hidden test |
|---|---|---|---|
| docker/docker.go | GetResolver | returns false instead of d.Dynamic | docker TestHiddenResolverHonorsDynamic |
| os/os.go | GetResolver | false instead of o.Dynamic | os TestHiddenResolverHonorsDynamic (array keyring) |
| oauth2/oauth2.go | GetResolver | true -> false | oauth2 TestHiddenResolverIsDynamic (httptest) |
| vault/vault.go | GetResolver | true -> false | vault TestHiddenResolverIsDynamic (httptest kv-v1) |
| googlecloud/googlecloud.go | GetResolver | true -> false | googlecloud TestHiddenResolverIsDynamic (mock token provider) |

Nothing removed from existing tests (docker's existing test only checks the default false).
Only 5 sites: jose, http, systemd are legitimately non-dynamic; systemd is linux-only. Fragile: os test is built on darwin/linux/windows only (uses an in-memory keyring).
