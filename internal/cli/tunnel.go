package cli

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/tunnel"
	"github.com/spf13/cobra"
)

// Flags owned by the tunnel command tree. They are bound while the tree is
// built below, so the parent only has to call rootCmd.AddCommand(tunnelCmd).
var (
	tunnelDomainFlag      string
	tunnelIDFlag          string
	tunnelCredentialsFlag string
	tunnelNameFlag        string
	tunnelRouteDNS        bool
	tunnelLogLines        int
	tunnelInstallVersion  string
	tunnelInstallForce    bool
)

// tunnelCmd is the command tree around the named Cloudflare tunnel that gives
// each local ogcode project one stable public URL. Bare `ogcode tunnel` is
// status, mirroring how the spec asks for a glanceable default.
var tunnelCmd = newTunnelCmd()

func newTunnelCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "tunnel",
		Short: "Stable per-project public URLs via a named Cloudflare tunnel",
		Long: `Give every local ogcode project one stable public URL through a named
Cloudflare tunnel: https://<slug>.<domain>/ routes to that project's server.

  ogcode tunnel              status (domain, running state, project table)
  ogcode tunnel install      download cloudflared for this OS/arch (one-time)
  ogcode tunnel login        sign in to Cloudflare in your browser (one-time)
  ogcode tunnel init         configure domain/tunnel and allocate this project
  ogcode tunnel start        start cloudflared in the background
  ogcode tunnel stop         stop the background cloudflared
  ogcode tunnel status       same as bare ` + "`ogcode tunnel`" + `
  ogcode tunnel url [dir]    print this project's stable URL (allocating it)
  ogcode tunnel list         table of allocated hostnames, ports and dirs
  ogcode tunnel sync         regenerate config (and optionally DNS) from allocations
  ogcode tunnel logs         tail the cloudflared log
  ogcode tunnel access       how to put Cloudflare Access in front of the URLs`,
		RunE:         runTunnelStatus,
		SilenceUsage: true,
	}

	installCmd := &cobra.Command{
		Use:          "install",
		Short:        "Download cloudflared for this OS/arch into ~/.ogcode/tunnel/bin (one-time)",
		Long:         "Downloads Cloudflare's official cloudflared release binary for this operating system and\narchitecture (macOS/Linux/Windows) into ~/.ogcode/tunnel/bin — no package manager, no sudo.\nA system cloudflared on PATH always wins; this only fills the gap when none exists.\n`--version` pins a release (default: latest); `--force` re-downloads the managed copy.",
		RunE:         runTunnelInstall,
		SilenceUsage: true,
	}
	installCmd.Flags().StringVar(&tunnelInstallVersion, "version", "", "cloudflared release to install, e.g. 2026.12.0 (default: latest)")
	installCmd.Flags().BoolVar(&tunnelInstallForce, "force", false, "Re-download even if a managed cloudflared already exists")

	loginCmd := &cobra.Command{
		Use:          "login",
		Short:        "Sign in to Cloudflare in your browser (one-time setup)",
		Long:         "Runs `cloudflared tunnel login`: opens dash.cloudflare.com in your browser to sign in and\ninstalls the origin certificate (~/.cloudflared/cert.pem) that tunnel create and DNS routing\nneed. Run this once per machine, before `ogcode tunnel init`. HTTPS tunnelling itself needs\nno API token; an API token with zone DNS edit rights is only an alternative for routing DNS",
		RunE:         runTunnelLogin,
		SilenceUsage: true,
	}

	initCmd := &cobra.Command{
		Use:          "init",
		Short:        "Configure the tunnel for a domain and allocate this project",
		RunE:         runTunnelInit,
		SilenceUsage: true,
	}
	initCmd.Flags().StringVar(&tunnelDomainFlag, "domain", "", "Public domain, e.g. ogcode.in (default: configured domain)")
	initCmd.Flags().StringVar(&tunnelIDFlag, "tunnel-id", "", "Existing Cloudflare tunnel ID (default: existing setting, else create one)")
	initCmd.Flags().StringVar(&tunnelCredentialsFlag, "credentials", "", "Path to the tunnel credentials JSON (default: ~/.cloudflared/<tunnel-id>.json)")
	initCmd.Flags().StringVar(&tunnelNameFlag, "name", "ogcode", "Name for a newly created tunnel")

	start := &cobra.Command{
		Use:          "start",
		Short:        "Start the tunnel in the background and print each project URL",
		RunE:         runTunnelStart,
		SilenceUsage: true,
	}

	stop := &cobra.Command{
		Use:          "stop",
		Short:        "Stop the background tunnel",
		RunE:         runTunnelStop,
		SilenceUsage: true,
	}

	status := &cobra.Command{
		Use:          "status",
		Short:        "Show tunnel settings, running state and the project table",
		RunE:         runTunnelStatus,
		SilenceUsage: true,
	}

	urlCmd := &cobra.Command{
		Use:          "url [dir]",
		Short:        "Print a project's stable URL, allocating one if needed",
		Args:         cobra.MaximumNArgs(1),
		RunE:         runTunnelURL,
		SilenceUsage: true,
	}

	list := &cobra.Command{
		Use:          "list",
		Short:        "List allocated hostnames, ports and project dirs",
		RunE:         runTunnelList,
		SilenceUsage: true,
	}

	syncCmd := &cobra.Command{
		Use:          "sync",
		Short:        "Regenerate the cloudflared config from current allocations",
		RunE:         runTunnelSync,
		SilenceUsage: true,
	}
	syncCmd.Flags().BoolVar(&tunnelRouteDNS, "route-dns", false, "Also route DNS for each allocated hostname")

	logs := &cobra.Command{
		Use:          "logs",
		Short:        "Tail the tunnel (cloudflared) log",
		RunE:         runTunnelLogs,
		SilenceUsage: true,
	}
	logs.Flags().IntVar(&tunnelLogLines, "lines", 50, "How many trailing lines to show")

	access := &cobra.Command{
		Use:          "access",
		Short:        "Show how to protect the tunnel URLs with Cloudflare Access",
		RunE:         runTunnelAccess,
		SilenceUsage: true,
	}

	cmd.AddCommand(installCmd, loginCmd, initCmd, start, stop, status, urlCmd, list, syncCmd, logs, access)
	return cmd
}

// loginHint is the one-line remedy the tunnel tree prints whenever a
// cloudflared call fails for want of authentication: sign in once in the
// browser, then retry. A var so tests can pin the wording cheaply.
var loginHint = "run `ogcode tunnel login` to sign in to Cloudflare in your browser, then retry"

// installHint is the one-line remedy when no cloudflared exists anywhere:
// the managed download, plus the login that follows it. Appended to the
// other tunnel commands' missing-binary errors (which CloudflaredPath
// already phrases as an install pointer).
var installHint = "run `ogcode tunnel install` to download cloudflared, then `ogcode tunnel login`"

// runTunnelInstall is `ogcode tunnel install`: download the official
// cloudflared for this OS/arch into ~/.ogcode/tunnel/bin. An existing
// managed copy is reported, not replaced, unless --force. When a system
// cloudflared is already on PATH it wins resolution, and this command says
// so — installing the managed copy is still allowed (it stays unused).
func runTunnelInstall(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if sys, err := tunnel.SystemCloudflaredPath(); err == nil {
		fmt.Printf("cloudflared already on PATH (%s%s) — ogcode will use it; the managed copy below stays unused.\n", sys, versionSuffix(ctx, sys))
	}
	info, err := tunnel.Install(ctx, tunnel.InstallOptions{Version: tunnelInstallVersion, Force: tunnelInstallForce, Stdout: cmd.OutOrStdout()})
	if err != nil {
		return fmt.Errorf("install cloudflared: \n\n%w\n\nManual alternatives: brew install cloudflared · winget install Cloudflare.cloudflared · apt install cloudflared — see https://github.com/cloudflare/cloudflared/releases", err)
	}
	if info.Reused {
		fmt.Printf("cloudflared %s already installed at %s — nothing to do (use --force to re-download).\n", orUnknownVersion(info.Version), info.Path)
	} else if info.SHA256 != "" {
		fmt.Printf("SHA-256 verified: %s\n", info.SHA256)
	}
	fmt.Println("Next: `ogcode tunnel login`, then `ogcode tunnel init --domain <your-domain>`.")
	return nil
}

// versionSuffix renders " (version X)" for a binary path, or "".
func versionSuffix(ctx context.Context, bin string) string {
	if v := tunnel.BinaryVersion(ctx, bin); v != "" {
		return " (version " + v + ")"
	}
	return ""
}

func orUnknownVersion(v string) string {
	if v == "" {
		return "(unknown version)"
	}
	return v
}

// runTunnelLogin is the one-click Cloudflare sign-in: forward to
// `cloudflared tunnel login`, which opens dash.cloudflare.com, lets the user
// pick (or create) their account and domain, and writes the origin
// certificate to ~/.cloudflared/cert.pem. Without it, `tunnel create` and
// `route dns` fail with Cloudflare auth errors that name no remedy.
// Stdout/stderr/stdin pass through so cloudflared's own URL prompt works.
func runTunnelLogin(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	bin, err := tunnel.CloudflaredPath()
	if err != nil {
		return err
	}
	c := exec.CommandContext(ctx, bin, "tunnel", "login")
	c.Stdout = os.Stdout
	c.Stderr = os.Stderr
	c.Stdin = os.Stdin
	if err := c.Run(); err != nil {
		return fmt.Errorf("tunnel: `cloudflared tunnel login` failed: %w — check your network connection and that you picked a domain on your Cloudflare account", err)
	}
	fmt.Println("Signed in to Cloudflare. Next: `ogcode tunnel init --domain <your-domain>`.")
	return nil
}

// loadTunnelSettings loads the machine-local tunnel settings, wrapping a
// corrupt state file in the wording the CLI uses everywhere else.
func loadTunnelSettings() (tunnel.Settings, error) {
	s, err := tunnel.LoadSettings()
	if err != nil {
		return s, fmt.Errorf("load tunnel settings: %w", err)
	}
	return s, nil
}

// expandHomePath expands a leading "~/" (or a bare "~") against the user's
// home directory. Any other path is returned unchanged.
func expandHomePath(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if path == "~" {
				return home
			}
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

func runTunnelInit(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	existing, err := loadTunnelSettings()
	if err != nil {
		return err
	}

	// Domain: flag > existing settings (LoadSettings already folds in the
	// OGCODE_TUNNEL_DOMAIN env var and ogcode.json via Execute's ApplyEnv).
	domain := tunnelDomainFlag
	if domain == "" {
		domain = existing.Domain
	}
	if domain == "" {
		return fmt.Errorf("tunnel: no domain configured — run `ogcode tunnel init --domain <domain>`, or set OGCODE_TUNNEL_DOMAIN / tunnelDomain in ogcode.json")
	}

	// Tunnel ID: flag > existing setting > create (or adopt by name).
	tunnelID := tunnelIDFlag
	if tunnelID == "" {
		tunnelID = existing.TunnelID
	}

	// Keep a previously chosen name/credentials when re-running init against
	// the same tunnel ID and the caller left the defaults in place.
	tunnelName := tunnelNameFlag
	if tunnelName == "ogcode" && tunnelID != "" && tunnelID == existing.TunnelID && existing.TunnelName != "" {
		tunnelName = existing.TunnelName
	}

	if tunnelID == "" {
		id, err := createCloudflaredTunnel(ctx, tunnelName)
		if err != nil {
			return err
		}
		tunnelID = id
	}

	credentials := tunnelCredentialsFlag
	if credentials == "" && existing.CredentialsFile != "" && tunnelID == existing.TunnelID {
		credentials = existing.CredentialsFile
	}
	if credentials == "" {
		home, err := os.UserHomeDir()
		if err != nil || home == "" {
			return fmt.Errorf("tunnel: cannot locate your home directory for the default credentials path ~/.cloudflared/%s.json: %w", tunnelID, err)
		}
		credentials = filepath.Join(home, ".cloudflared", tunnelID+".json")
	}
	credentials = expandHomePath(credentials)

	settings := tunnel.Settings{
		Domain:          domain,
		TunnelID:        tunnelID,
		CredentialsFile: credentials,
		TunnelName:      tunnelName,
	}

	// Save first, even if the credentials check below fails: status can then
	// explain exactly what is missing instead of reporting "not configured".
	if err := tunnel.SaveSettings(settings); err != nil {
		return fmt.Errorf("save tunnel settings: %w", err)
	}
	if _, err := os.Stat(credentials); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("tunnel: credentials file not found at %s — run `cloudflared tunnel create %s` — or %s — (or pass --credentials <path>); settings were saved, so `ogcode tunnel status` shows what is still missing", credentials, tunnelName, loginHint)
		}
		return fmt.Errorf("tunnel: cannot check credentials file %s: %w (settings were saved)", credentials, err)
	}

	cwd, err := os.Getwd()
	if err != nil {
		return fmt.Errorf("current directory: %w", err)
	}
	hostname, err := tunnel.HostFor(cwd)
	if err != nil {
		return fmt.Errorf("allocate a hostname for this project: %w", err)
	}

	entries, err := tunnel.Entries()
	if err != nil {
		return fmt.Errorf("load tunnel entries: %w", err)
	}
	if err := tunnel.WriteConfig(settings, entries); err != nil {
		return fmt.Errorf("write tunnel config: %w", err)
	}

	// DNS routing is best-effort during init: the tunnel works as soon as it
	// starts, and a routing failure (not logged in, domain on another
	// account, …) should not undo a good setup.
	if err := tunnel.RouteDNS(ctx, settings, hostname); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not route DNS for %s: %v\n", hostname, err)
		fmt.Fprintf(os.Stderr, "  route it manually with: cloudflared tunnel route dns %s %s (or CLOUDFLARE_API_TOKEN=… ogcode tunnel sync --route-dns; %s)\n", tunnelID, hostname, loginHint)
	}

	fmt.Printf("Tunnel ready: https://%s\n", hostname)
	fmt.Println("Protect it with Cloudflare Access — run `ogcode tunnel access` for the dashboard steps.")
	return nil
}

// createCloudflaredTunnel creates (or adopts, by exact name) a named tunnel
// and returns its ID. `cloudflared tunnel create` prints the ID but the
// tabular `tunnel list` is the stable machine-readable source, so both the
// fresh-create and the already-exists paths resolve the ID through it.
func createCloudflaredTunnel(ctx context.Context, name string) (string, error) {
	bin, err := tunnel.CloudflaredPath()
	if err != nil {
		return "", err
	}

	createOut, createErr := exec.CommandContext(ctx, bin, "tunnel", "create", name).CombinedOutput()
	_ = createOut // the list below is authoritative; createErr only matters if the list also fails.

	listOut, listErr := exec.CommandContext(ctx, bin, "tunnel", "list").CombinedOutput()
	if listErr != nil {
		if createErr != nil {
			return "", fmt.Errorf("tunnel: `cloudflared tunnel create %s` failed (%v) and `cloudflared tunnel list` also failed (%v) — %s:\n%s", name, createErr, listErr, loginHint, strings.TrimSpace(string(listOut)))
		}
		return "", fmt.Errorf("tunnel: `cloudflared tunnel list` failed: %v — %s:\n%s", listErr, loginHint, strings.TrimSpace(string(listOut)))
	}

	id, ok := parseTunnelList(string(listOut), name)
	if !ok {
		if createErr != nil {
			return "", fmt.Errorf("tunnel: could not find tunnel %q in `cloudflared tunnel list` output (create also failed: %v) — %s:\n%s", name, createErr, loginHint, strings.TrimSpace(string(listOut)))
		}
		return "", fmt.Errorf("tunnel: could not find tunnel %q in `cloudflared tunnel list` output — %s:\n%s", name, loginHint, strings.TrimSpace(string(listOut)))
	}
	return id, nil
}

// parseTunnelList extracts the tunnel ID for an exact tunnel name from
// `cloudflared tunnel list` output: tabular ID / NAME / CREATED columns,
// either space-aligned or tab-separated. The header row and any malformed
// (short) lines are skipped; name matching is exact, so "ogcode" never
// matches "ogcode-dev".
func parseTunnelList(out, name string) (string, bool) {
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[0] == "ID" && fields[1] == "NAME" {
			continue
		}
		if fields[1] == name {
			return fields[0], true
		}
	}
	return "", false
}

func runTunnelStart(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	settings, err := loadTunnelSettings()
	if err != nil {
		return err
	}
	if err := settings.Validate(); err != nil {
		return fmt.Errorf("tunnel settings: %w — run `ogcode tunnel init --domain <domain>` first", err)
	}

	entries, err := tunnel.Entries()
	if err != nil {
		return fmt.Errorf("load tunnel entries: %w", err)
	}
	if err := tunnel.WriteConfig(settings, entries); err != nil {
		return fmt.Errorf("write tunnel config: %w", err)
	}

	state, err := tunnel.Start(ctx, settings)
	if err != nil {
		return fmt.Errorf("start tunnel: %w", err)
	}

	if state.PID != 0 {
		fmt.Printf("Tunnel running (pid %d).\n", state.PID)
	} else {
		fmt.Println("Tunnel running.")
	}
	if len(entries) == 0 {
		fmt.Println("No projects allocated yet — run `ogcode tunnel url` in a project or `ogcode serve` there once.")
		return nil
	}
	for _, e := range entries {
		fmt.Printf("https://%s\n", e.Hostname)
	}
	return nil
}

func runTunnelStop(cmd *cobra.Command, args []string) error {
	state, hadState := tunnel.LoadState()
	if err := tunnel.Stop(); err != nil {
		return fmt.Errorf("stop tunnel: %w", err)
	}
	if !hadState {
		fmt.Println("Tunnel is not running.")
		return nil
	}
	if state.PID != 0 {
		fmt.Printf("Stopped the tunnel (pid %d).\n", state.PID)
	} else {
		fmt.Println("Stopped the tunnel.")
	}
	return nil
}

func runTunnelStatus(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	settings, err := loadTunnelSettings()
	if err != nil {
		return err
	}

	orDash := func(v string) string {
		if v == "" {
			return "—"
		}
		return v
	}

	running := tunnel.Running(ctx)
	runningText := "not running"
	if running {
		runningText = "running"
	}

	fmt.Printf("Domain:     %s\n", orDash(settings.Domain))
	fmt.Printf("Tunnel ID:  %s\n", orDash(settings.TunnelID))
	if settings.TunnelName != "" {
		fmt.Printf("Tunnel name: %s\n", settings.TunnelName)
	}
	fmt.Printf("Running:    %s\n", runningText)
	printCloudflaredBinary(ctx)
	if state, ok := tunnel.LoadState(); ok {
		if state.PID != 0 {
			fmt.Printf("PID:        %d\n", state.PID)
		}
		if !state.StartedAt.IsZero() {
			fmt.Printf("Started:    %s\n", state.StartedAt.Format(time.RFC3339))
		}
	}
	if settings.CredentialsFile != "" {
		if _, err := os.Stat(settings.CredentialsFile); os.IsNotExist(err) {
			fmt.Printf("Credentials: missing at %s — %s\n", settings.CredentialsFile, loginHint)
		}
	}
	if settings.Domain == "" || settings.TunnelID == "" {
		fmt.Println("Not configured yet — run `ogcode tunnel install` (if cloudflared is missing), `ogcode tunnel login`, then `ogcode tunnel init --domain <domain>`.")
	}

	entries, err := tunnel.Entries()
	if err != nil {
		return fmt.Errorf("load tunnel entries: %w", err)
	}
	fmt.Println()
	return printTunnelEntries(entries)
}

func runTunnelURL(cmd *cobra.Command, args []string) error {
	dir := ""
	if len(args) > 0 {
		dir = args[0]
	} else {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("current directory: %w", err)
		}
		dir = cwd
	}

	hostname, err := tunnel.HostFor(dir)
	if err != nil {
		return fmt.Errorf("allocate a hostname for %s: %w", dir, err)
	}
	fmt.Printf("https://%s\n", hostname)

	// Entries joins allocations with the recorded project ports, so a zero
	// port here means this project has never run `ogcode serve` on this
	// machine: the URL exists, but nothing will answer behind it yet.
	if entries, err := tunnel.Entries(); err == nil {
		for _, e := range entries {
			if e.Hostname == hostname && e.Port == 0 {
				fmt.Fprintln(os.Stderr, "warning: no recorded port — run `ogcode serve` here once")
				break
			}
		}
	}
	return nil
}

func runTunnelList(cmd *cobra.Command, args []string) error {
	// Listing deliberately does not require configured settings: allocations
	// on disk are still worth showing (and explain themselves in status).
	entries, err := tunnel.Entries()
	if err != nil {
		return fmt.Errorf("load tunnel entries: %w", err)
	}
	return printTunnelEntries(entries)
}

func runTunnelSync(cmd *cobra.Command, args []string) error {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	settings, err := loadTunnelSettings()
	if err != nil {
		return err
	}
	if err := settings.Validate(); err != nil {
		return fmt.Errorf("tunnel settings: %w — run `ogcode tunnel init --domain <domain>` first", err)
	}

	entries, err := tunnel.Sync(ctx, settings, tunnelRouteDNS)
	if err != nil {
		return fmt.Errorf("sync tunnel: %w", err)
	}
	return printTunnelEntries(entries)
}

func runTunnelLogs(cmd *cobra.Command, args []string) error {
	lines := tunnelLogLines
	if lines <= 0 {
		lines = 50
	}
	return tailFile(tunnel.LogPath(), lines, os.Stdout)
}

func runTunnelAccess(cmd *cobra.Command, args []string) error {
	settings, err := loadTunnelSettings()
	if err != nil {
		return err
	}
	fmt.Print(accessInstructions(settings.Domain))
	return nil
}

// printCloudflaredBinary shows which cloudflared ogcode resolves — system
// PATH, env override, or the managed download — and, when none exists,
// the install remedy. Managed means the copy `ogcode tunnel install` put
// in ~/.ogcode/tunnel/bin; anything else is reported by its path alone.
func printCloudflaredBinary(ctx context.Context) {
	bin, err := tunnel.CloudflaredPath()
	if err != nil {
		fmt.Printf("Binary:     missing — %s\n", installHint)
		return
	}
	kind := "system"
	if bin == tunnel.ManagedBinPath() {
		kind = "managed"
	} else if strings.TrimSpace(os.Getenv("OGCODE_CLOUDFLARED")) != "" {
		kind = "OGCODE_CLOUDFLARED"
	}
	fmt.Printf("Binary:     %s (%s)%s\n", bin, kind, versionSuffix(ctx, bin))
}

// accessInstructions is the human-facing recipe for putting one wildcard
// Cloudflare Access application in front of every project hostname. It is a
// pure function so the wording (wildcard, placeholder domain) is testable
// without touching settings or the network.
func accessInstructions(domain string) string {
	shown := domain
	hint := ""
	if shown == "" {
		shown = "<your-domain>"
		hint = "\nNo domain is configured yet — set one with `ogcode tunnel init --domain <domain>` first.\n"
	}

	return fmt.Sprintf(`Cloudflare Access — one wildcard application for every project URL

URLs look like https://<project>.%s/ — create a single Access application
for *.%s and every current and future project hostname is covered, with no
per-host app to maintain.

Dashboard steps:
1. Cloudflare dashboard -> your zone -> Zero Trust -> Access -> Applications
   -> Add an application -> Self-hosted.
2. Application name: ogcode. Subdomain: *  Domain: %s  Path: (leave blank).
3. Add a policy that matches you, e.g. Allow -> Emails containing your address
   (or your identity provider group).
4. Save the application. Applications evaluate in order, so keep this
   wildcard app the one that fronts *.%s.

ogcode's own authentication still applies behind Access: Access is the outer
gate at the edge, and each project's login/session checks run unchanged
behind it.
%s`, shown, shown, shown, shown, hint)
}

// printTunnelEntries renders the shared HOSTNAME / PORT / DIR table. A zero
// port means no `ogcode serve` has been recorded for that dir yet.
func printTunnelEntries(entries []tunnel.Entry) error {
	if len(entries) == 0 {
		fmt.Println("No projects allocated yet — run `ogcode tunnel init --domain <domain>` or `ogcode tunnel url` in a project.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "HOSTNAME\tPORT\tDIR")
	for _, e := range entries {
		port := "—"
		if e.Port != 0 {
			port = fmt.Sprintf("%d", e.Port)
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", e.Hostname, port, e.Dir)
	}
	return w.Flush()
}
