package cli

import (
	"os"
	"testing"
)

// restoreEnv puts a variable back to its pre-test state.
func restoreEnv(t *testing.T, name string) {
	t.Helper()
	orig, had := os.LookupEnv(name)
	t.Cleanup(func() {
		if had {
			os.Setenv(name, orig)
		} else {
			os.Unsetenv(name)
		}
	})
}

func TestStripMallocDebugEnvRemovesLeakedVars(t *testing.T) {
	for _, name := range mallocDebugEnvVars {
		restoreEnv(t, name)
		os.Setenv(name, "1")
	}
	restoreEnv(t, "OGCODE_KEEP_MALLOC_LOGGING")
	os.Unsetenv("OGCODE_KEEP_MALLOC_LOGGING")

	stripMallocDebugEnv()

	for _, name := range mallocDebugEnvVars {
		if _, ok := os.LookupEnv(name); ok {
			t.Errorf("%s still set after stripMallocDebugEnv", name)
		}
	}
}

func TestStripMallocDebugEnvHonorsOptIn(t *testing.T) {
	for _, name := range mallocDebugEnvVars {
		restoreEnv(t, name)
		os.Setenv(name, "1")
	}
	restoreEnv(t, "OGCODE_KEEP_MALLOC_LOGGING")
	os.Setenv("OGCODE_KEEP_MALLOC_LOGGING", "1")

	stripMallocDebugEnv()

	for _, name := range mallocDebugEnvVars {
		if _, ok := os.LookupEnv(name); !ok {
			t.Errorf("%s removed despite OGCODE_KEEP_MALLOC_LOGGING=1", name)
		}
	}
}
