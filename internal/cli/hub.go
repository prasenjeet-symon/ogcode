package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/prasenjeet-symon/ogcode/internal/hub"
	"github.com/spf13/cobra"
)

// Flags owned by the hub command tree. They are bound while the tree is built
// below, so the parent only has to call rootCmd.AddCommand(hubCmd).
var (
	hubPort     int
	hubQuiet    bool
	hubShowKey  bool
	hubLogLines int
)

// hubCmd is the command tree around the local browser hub. `ogcode hub` runs
// it in the foreground; the subcommands inspect, stop, re-key and install it.
var hubCmd = newHubCmd()

func newHubCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "hub",
		Short: "Run the local browser hub the ogweb extension connects to",
		Long: `Run the machine-local browser hub in the foreground.

The hub binds one loopback port (7800 by default), owns one permanent key at
~/.ogcode/hub-key, and multiplexes every running ogcode project behind one
websocket the ogweb extension connects to once. Project servers and the
takeover bridge stay unchanged: the hub reads each project's loopback pair
endpoint and speaks the existing bridge protocol to it.

  ogcode hub                 run in the foreground
  ogcode hub status          hub port and one row per project
  ogcode hub stop            ask a running hub to shut down
  ogcode hub rotate-key      mint a new key; the extension re-pairs once
  ogcode hub logs            tail the hub log
  ogcode hub key [--show]    print the key file path (or the key itself)
  ogcode hub install         start the hub at login (launchd / systemd --user)
  ogcode hub uninstall       remove that login service`,
		RunE:         runHub,
		SilenceUsage: true,
	}
	cmd.Flags().IntVar(&hubPort, "port", hub.DefaultPort, "Loopback port to listen on")
	cmd.Flags().BoolVar(&hubQuiet, "quiet", false, "Do not print the startup banner")

	run := &cobra.Command{
		Use:          "run",
		Short:        "Run the hub in the foreground (the default)",
		RunE:         runHub,
		SilenceUsage: true,
	}
	run.Flags().IntVar(&hubPort, "port", hub.DefaultPort, "Loopback port to listen on")
	run.Flags().BoolVar(&hubQuiet, "quiet", false, "Do not print the startup banner")

	status := &cobra.Command{
		Use:          "status",
		Short:        "Show the hub port and one row per project",
		RunE:         runHubStatus,
		SilenceUsage: true,
	}
	stop := &cobra.Command{
		Use:          "stop",
		Short:        "Ask a running hub to shut down",
		RunE:         runHubStop,
		SilenceUsage: true,
	}
	rotate := &cobra.Command{
		Use:          "rotate-key",
		Short:        "Mint a new hub key and make the extension re-pair once",
		RunE:         runHubRotateKey,
		SilenceUsage: true,
	}
	logs := &cobra.Command{
		Use:          "logs",
		Short:        "Tail the hub log",
		RunE:         runHubLogs,
		SilenceUsage: true,
	}
	logs.Flags().IntVar(&hubLogLines, "lines", 50, "How many trailing lines to show")
	key := &cobra.Command{
		Use:          "key",
		Short:        "Print the hub key file path (and the key with --show)",
		RunE:         runHubKey,
		SilenceUsage: true,
	}
	key.Flags().BoolVar(&hubShowKey, "show", false, "Print the key itself, not just its path")
	install := &cobra.Command{
		Use:          "install",
		Short:        "Start the hub at login through launchd (darwin) or systemd --user (linux)",
		RunE:         runHubInstall,
		SilenceUsage: true,
	}
	uninstall := &cobra.Command{
		Use:          "uninstall",
		Short:        "Remove the hub's login service",
		RunE:         runHubUninstall,
		SilenceUsage: true,
	}

	cmd.AddCommand(run, status, stop, rotate, logs, key, install, uninstall)
	return cmd
}

// runHub is the foreground daemon. Ctrl+C and SIGTERM end it through the
// context, the same way POST /api/hub/stop does.
func runHub(cmd *cobra.Command, args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return hub.Run(ctx, hub.Options{Port: hubPort, Quiet: hubQuiet})
}

// hubStatus is the decoded GET /api/hub/status body, kept local so the CLI does
// not depend on the hub's unexported view type.
type hubStatus struct {
	Ok      bool `json:"ok"`
	Servers []struct {
		Server  string `json:"server"`
		Project string `json:"project"`
		Dir     string `json:"dir"`
		Port    int    `json:"port"`
		Status  string `json:"status"`
		Version string `json:"version"`
	} `json:"servers"`
}

// runningHub returns the live hub's info, or ok=false with a clean explanation
// already printed. A missing or stale hub.json is not an error: it is just a
// hub that is not running.
func runningHub(ctx context.Context) (hub.Info, bool, error) {
	info, ok := hub.LoadInfo()
	if !ok || !hub.Health(ctx, info.Port) {
		fmt.Println("ogcode hub is not running.")
		return hub.Info{}, false, nil
	}
	return info, true, nil
}

func runHubStatus(cmd *cobra.Command, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	info, running, err := runningHub(ctx)
	if err != nil || !running {
		return err
	}

	var status hubStatus
	if err := hubRequest(ctx, info, http.MethodGet, "/api/hub/status", &status); err != nil {
		return err
	}

	fmt.Printf("ogcode hub on http://127.0.0.1:%d\n", info.Port)
	if len(status.Servers) == 0 {
		fmt.Println("No projects registered yet — start one with `ogcode serve`.")
		return nil
	}
	fmt.Println()
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "PROJECT\tDIR\tPORT\tSTATUS\tVERSION")
	for _, s := range status.Servers {
		version := s.Version
		if version == "" {
			version = "—"
		}
		fmt.Fprintf(w, "%s\t%s\t%d\t%s\t%s\n", s.Project, s.Dir, s.Port, s.Status, version)
	}
	return w.Flush()
}

func runHubStop(cmd *cobra.Command, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	info, running, err := runningHub(ctx)
	if err != nil || !running {
		return err
	}
	if err := hubRequest(ctx, info, http.MethodPost, "/api/hub/stop", nil); err != nil {
		return err
	}
	fmt.Println("Stopped the ogcode hub.")
	return nil
}

func runHubRotateKey(cmd *cobra.Command, args []string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	info, running, err := runningHub(ctx)
	if err != nil || !running {
		return err
	}
	if err := hubRequest(ctx, info, http.MethodPost,
		"/api/hub/key?action=rotate", nil); err != nil {
		return err
	}
	fmt.Println("Rotated the hub key.")
	fmt.Println("The ogweb extension picks the new key up on its own; press Re-pair in its side panel if it does not.")
	return nil
}

func runHubLogs(cmd *cobra.Command, args []string) error {
	lines := hubLogLines
	if lines <= 0 {
		lines = 50
	}
	path := hub.LogPath()
	if err := tailFile(path, lines, os.Stdout); err != nil {
		return err
	}
	return nil
}

func runHubKey(cmd *cobra.Command, args []string) error {
	path := hub.KeyPath()
	if !hubShowKey {
		fmt.Println(path)
		return nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Println("No hub key yet — run `ogcode hub` once, or let a project start it.")
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the hub key: %w", err)
	}
	fmt.Println(strings.TrimSpace(string(data)))
	return nil
}

func runHubInstall(cmd *cobra.Command, args []string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("locate the ogcode executable: %w", err)
	}
	path, content, err := hubServiceFile(exe, runtime.GOOS)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("create the service directory: %w", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	fmt.Println("Installed the ogcode hub login service:")
	fmt.Println("  " + path)
	switch runtime.GOOS {
	case "darwin":
		fmt.Printf("Start it now with: launchctl load -w %s\n", path)
	case "linux":
		fmt.Println("Start it now with: systemctl --user daemon-reload && systemctl --user enable --now ogcode-hub.service")
	}
	return nil
}

func runHubUninstall(cmd *cobra.Command, args []string) error {
	path, _, err := hubServiceFile("", runtime.GOOS)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			fmt.Println("No ogcode hub login service installed.")
			return nil
		}
		return fmt.Errorf("remove %s: %w", path, err)
	}
	fmt.Println("Removed the ogcode hub login service:")
	fmt.Println("  " + path)
	switch runtime.GOOS {
	case "darwin":
		fmt.Printf("Unload it from the current session with: launchctl unload %s\n", path)
	case "linux":
		fmt.Println("Stop it in the current session with: systemctl --user disable --now ogcode-hub.service")
	}
	return nil
}

// hubServiceFile names the login service for a GOOS and renders its content.
// The executable is only needed for the content, so uninstall passes "".
func hubServiceFile(exe, goos string) (path, content string, err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", fmt.Errorf("find the home directory: %w", err)
	}
	logPath := hub.LogPath()
	switch goos {
	case "darwin":
		path = filepath.Join(home, "Library", "LaunchAgents", "com.ogcode.hub.plist")
		content = fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.ogcode.hub</string>
  <key>ProgramArguments</key>
  <array>
    <string>%s</string>
    <string>hub</string>
    <string>--quiet</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>StandardOutPath</key>
  <string>%s</string>
  <key>StandardErrorPath</key>
  <string>%s</string>
</dict>
</plist>
`, exe, logPath, logPath)
	case "linux":
		path = filepath.Join(home, ".config", "systemd", "user", "ogcode-hub.service")
		content = fmt.Sprintf(`[Unit]
Description=ogcode hub
After=network.target

[Service]
ExecStartPre=/bin/mkdir -p %s
ExecStart=%s hub --quiet
Restart=always
RestartSec=2
StandardOutput=append:%s
StandardError=append:%s

[Install]
WantedBy=default.target
`, filepath.Dir(logPath), exe, logPath, logPath)
	default:
		return "", "", fmt.Errorf("hub install is not supported on %s — run `ogcode hub` from a login script instead", goos)
	}
	return path, content, nil
}

// hubRequest calls one keyed hub endpoint and decodes a JSON reply into out
// when out is non-nil.
func hubRequest(ctx context.Context, info hub.Info, method, path string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	target := "http://127.0.0.1:" + fmt.Sprint(info.Port) + path
	req, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return fmt.Errorf("hub request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+info.Key)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("hub is not answering on 127.0.0.1:%d: %w", info.Port, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("hub: %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out); err != nil {
			return fmt.Errorf("hub reply: %w", err)
		}
	}
	return nil
}

// tailFile writes the last lines of path to w. A log that does not exist yet is
// not an error: the hub has simply not run.
func tailFile(path string, lines int, w io.Writer) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		fmt.Fprintf(w, "No hub log yet at %s.\n", path)
		return nil
	}
	if err != nil {
		return fmt.Errorf("open the hub log: %w", err)
	}
	defer f.Close()

	if lines < 0 {
		lines = 0
	}
	// ring is a circular buffer: next always indexes the slot the next
	// line overwrites, so keeping the last lines costs O(1) per line
	// instead of shifting the whole window on every line.
	ring := make([]string, lines)
	next, count, total := 0, 0, 0
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for scanner.Scan() {
		total++
		if lines == 0 {
			continue
		}
		ring[next] = scanner.Text()
		next++
		if next == lines {
			next = 0
		}
		if count < lines {
			count++
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read the hub log: %w", err)
	}
	if total == 0 {
		fmt.Fprintf(w, "The hub log at %s is empty.\n", path)
		return nil
	}
	start := 0
	if count == lines {
		start = next // the oldest kept line sits where the next write lands
	}
	for i := 0; i < count; i++ {
		fmt.Fprintln(w, ring[(start+i)%lines])
	}
	return nil
}
