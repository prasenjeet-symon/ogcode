package cli

import (
	"os"
	"testing"
)

// TestPreviewDomainFlagRegistered pins that `ogcode serve --preview-domain`
// is a proper parameter: registered as a persistent root flag (so bare
// `ogcode` accepts it too, exactly like --port) and inherited by serve.
func TestPreviewDomainFlagRegistered(t *testing.T) {
	if f := rootCmd.PersistentFlags().Lookup("preview-domain"); f == nil {
		t.Fatal("root --preview-domain flag not registered")
	}
	if f := serveCmd.InheritedFlags().Lookup("preview-domain"); f == nil {
		t.Fatal("serve does not inherit --preview-domain")
	}
	// The serve command shows it in its own help surface.
	if f := serveCmd.Flags().Lookup("preview-domain"); f == nil {
		// Local flags do not include inherited ones; InheritedFlags above is
		// the contract. Flag presence there is enough.
		_ = f
	}
}

// TestApplyExplicitFlagEnvPreviewDomain pins the precedence an explicit
// --preview-domain flag gets: it is exported as OGCODE_PREVIEW_DOMAIN after
// ogcode.json has been applied (Execute -> config.Load().ApplyEnv), so the
// flag beats both the config file and a shell-exported variable. An unset
// flag changes nothing, leaving the config/env/default chain intact.
func TestApplyExplicitFlagEnvPreviewDomain(t *testing.T) {
	oldFlag := previewDomainFlag
	t.Cleanup(func() { previewDomainFlag = oldFlag })

	t.Run("flag beats env and config", func(t *testing.T) {
		t.Setenv("OGCODE_PREVIEW_DOMAIN", "from-the-environment.example.com")
		previewDomainFlag = "from-the-flag.example.com"
		applyExplicitFlagEnv()
		if got := os.Getenv("OGCODE_PREVIEW_DOMAIN"); got != "from-the-flag.example.com" {
			t.Fatalf("OGCODE_PREVIEW_DOMAIN = %q, want the flag value", got)
		}
	})

	t.Run("unset flag leaves env untouched", func(t *testing.T) {
		t.Setenv("OGCODE_PREVIEW_DOMAIN", "from-the-environment.example.com")
		previewDomainFlag = ""
		applyExplicitFlagEnv()
		if got := os.Getenv("OGCODE_PREVIEW_DOMAIN"); got != "from-the-environment.example.com" {
			t.Fatalf("OGCODE_PREVIEW_DOMAIN = %q, want the environment value preserved", got)
		}
	})

	t.Run("unset flag and unset env stay unset", func(t *testing.T) {
		os.Unsetenv("OGCODE_PREVIEW_DOMAIN")
		previewDomainFlag = ""
		applyExplicitFlagEnv()
		if _, ok := os.LookupEnv("OGCODE_PREVIEW_DOMAIN"); ok {
			t.Fatal("OGCODE_PREVIEW_DOMAIN should remain unset")
		}
	})
}
