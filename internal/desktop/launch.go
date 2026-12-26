package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	desktopapp "github.com/prasenjeet-symon/ogcode/desktop"
)

// embeddedFiles is the seam over the embedded shell app files. desktop.Files()
// returns main.js, preload.js and package.json.
var embeddedFiles = desktopapp.Files

// SyncApp writes the embedded desktop shell files into AppDir, overwriting
// older copies (atomically, per file) so the shell always runs the files baked
// into this binary.
func SyncApp() error {
	dir, err := AppDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create desktop app directory %s: %w", dir, err)
	}
	root, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	for name, data := range embeddedFiles() {
		target := filepath.Join(root, filepath.FromSlash(name))
		if !withinDir(root, target) {
			return fmt.Errorf("embedded desktop file %q escapes %s", name, root)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		tmp := target + ".tmp"
		if err := os.WriteFile(tmp, data, 0o644); err != nil {
			return fmt.Errorf("write %s: %w", target, err)
		}
		if err := os.Rename(tmp, target); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("install %s: %w", target, err)
		}
	}
	return nil
}

// LaunchOptions configures one Electron shell launch.
type LaunchOptions struct {
	// URL is the ogcode server the main window opens (--ogcode-url).
	URL string
	// ControlPort is the loopback port of the shell control bridge
	// (--ogcode-control-port).
	ControlPort int
	// ProjectDir is the project this window serves; it keys the Electron
	// user-data profile (see UserDataDirForProject) so windows for different
	// projects never share one Chromium profile. Empty falls back to the
	// universal profile. It also keys the window identity: the project's name
	// beside "ogcode", its own macOS app bundle and its project-coloured icon.
	ProjectDir string
	// ProjectColor is the project's accent colour ("#rrggbb") from its theme.
	// Empty, or the theme's default black, derives a stable colour from
	// ProjectDir instead (see ProjectColor).
	ProjectColor string
	// ExtraEnv entries ("KEY=value") are appended to the inherited environment.
	ExtraEnv []string
}

// Process is a running Electron shell.
type Process struct {
	cmd      *exec.Cmd
	waitOnce sync.Once
	waitErr  error
}

// Wait waits for the shell to exit and returns its exit status. It may be
// called more than once; every call returns the same result.
func (p *Process) Wait() error {
	p.waitOnce.Do(func() { p.waitErr = p.cmd.Wait() })
	return p.waitErr
}

// PID is the shell process id, or 0 before the process is started.
func (p *Process) PID() int {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return 0
	}
	return p.cmd.Process.Pid
}

// Signal sends sig to the shell process.
func (p *Process) Signal(sig os.Signal) error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return errors.New("desktop process is not running")
	}
	return p.cmd.Process.Signal(sig)
}

// Kill terminates the shell process immediately.
func (p *Process) Kill() error {
	if p == nil || p.cmd == nil || p.cmd.Process == nil {
		return errors.New("desktop process is not running")
	}
	return p.cmd.Process.Kill()
}

// Start syncs the embedded app files, then launches the Electron runtime with
// AppDir as its entry point and --ogcode-url / --ogcode-control-port.
// Stdout/stderr are wired to this process's. The context only governs
// starting: the returned Process runs until it exits or is signalled.
func Start(ctx context.Context, opts LaunchOptions) (*Process, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := SyncApp(); err != nil {
		return nil, err
	}
	if err := brandRuntime(); err != nil {
		return nil, err
	}
	exe, err := ExecutablePath()
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(exe); err != nil {
		return nil, fmt.Errorf("desktop runtime is not installed at %s (run Ensure first): %w", exe, err)
	}
	// The project's own identity (name beside "ogcode", tinted icon, and on
	// macOS its own app bundle) is cosmetic: a failure here must not stop the
	// window from opening, so it falls back to the shared ogcode identity.
	identity, err := PrepareProject(opts.ProjectDir, opts.ProjectColor)
	if err != nil {
		fmt.Fprintf(os.Stderr, "ogcode desktop: per-project window identity unavailable: %v\n", err)
		identity = nil
	}
	if identity != nil && identity.Executable != "" {
		exe = identity.Executable
	}
	appDir, err := AppDir()
	if err != nil {
		return nil, err
	}
	userDataDir, err := UserDataDirForProject(opts.ProjectDir)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(userDataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create desktop user-data directory %s: %w", userDataDir, err)
	}
	args := []string{
		appDir,
		"--ogcode-url=" + opts.URL,
		fmt.Sprintf("--ogcode-control-port=%d", opts.ControlPort),
		"--ogcode-user-data=" + userDataDir,
	}
	if identity != nil {
		args = append(args,
			"--ogcode-project-name="+identity.Project,
			"--ogcode-project-id="+identity.ID,
			"--ogcode-project-color="+identity.Color,
			"--ogcode-icon-png="+identity.IconPNG,
			"--ogcode-icon-icns="+identity.IconICNS,
			"--ogcode-icon-ico="+identity.IconICO,
		)
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = os.Environ()
	if len(opts.ExtraEnv) > 0 {
		cmd.Env = append(cmd.Env, opts.ExtraEnv...)
	}
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start electron runtime %s: %w", exe, err)
	}
	return &Process{cmd: cmd}, nil
}

// controlPollInterval is how often WaitControl probes /health.
var controlPollInterval = 250 * time.Millisecond

// WaitControl polls GET <url>/health until it answers 200 with {"ok":true}, or
// ctx ends. Pass the loopback control base URL, e.g. http://127.0.0.1:<port>.
func WaitControl(ctx context.Context, baseURL string) error {
	endpoint := strings.TrimRight(baseURL, "/")
	if !strings.HasSuffix(endpoint, "/health") {
		endpoint += "/health"
	}
	client := &http.Client{Timeout: 2 * time.Second}
	var lastErr error
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return fmt.Errorf("health request: %w", err)
		}
		resp, err := client.Do(req)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK && readErr == nil {
				var health struct {
					OK bool `json:"ok"`
				}
				if json.Unmarshal(body, &health) == nil && health.OK {
					return nil
				}
				lastErr = fmt.Errorf("unexpected health response %s", strings.TrimSpace(string(body)))
			} else if readErr != nil {
				lastErr = readErr
			} else {
				lastErr = fmt.Errorf("health returned %s", resp.Status)
			}
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return fmt.Errorf("desktop control bridge at %s did not become ready: %w (last probe: %v)", baseURL, ctx.Err(), lastErr)
			}
			return fmt.Errorf("desktop control bridge at %s did not become ready: %w", baseURL, ctx.Err())
		case <-time.After(controlPollInterval):
		}
	}
}
