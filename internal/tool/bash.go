package tool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"runtime"
	"time"
)

type BashTool struct{}

func (BashTool) ID() string { return "bash" }
func (BashTool) Description() string {
	if runtime.GOOS == "windows" {
		return "Execute a shell command and return the output, with cwd set to the session dir. Commands are executed via \"cmd /c\" (Windows cmd.exe) — write Windows cmd.exe-compatible syntax, not POSIX sh. A catastrophic-command denylist refuses some commands (e.g. recursive root/home deletion, mkfs, raw-disk writes). Output is tail-truncated at 50KB/2000 lines. Files a command changes are recorded as unattributed mutations: a later edit to one refuses until you re-read it. An empty command succeeds as a no-op."
	}
	return "Execute a shell command and return the output, with cwd set to the session dir. Commands are executed via \"sh -c\" (POSIX sh) — write POSIX-compatible shell, not bash-only syntax. A catastrophic-command denylist refuses some commands (e.g. recursive root/home deletion, mkfs, raw-disk writes). Output is tail-truncated at 50KB/2000 lines. Files a command changes are recorded as unattributed mutations: a later edit to one refuses until you re-read it. An empty command succeeds as a no-op."
}
func (BashTool) Parameters() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"command": {"type": "string", "description": "The shell command to execute. cwd is the session dir. A catastrophic-command denylist refuses some commands; empty succeeds as a no-op. Output is tail-truncated at 50KB/2000 lines."},
			"timeout": {"type": "integer", "description": "Timeout in seconds (default 120; an explicit 0 or negative value runs without a timeout)"}
		},
		"required": ["command"]
	}`)
}

func (BashTool) Execute(ctx context.Context, args json.RawMessage, tctx Context) (Result, error) {
	var input struct {
		Command string `json:"command"`
		// A pointer so an absent timeout keeps the documented 120s default
		// while an explicitly given 0 or negative means "no deadline": as a
		// plain int both arrive as 0 and the two readings could not be told
		// apart.
		Timeout *int `json:"timeout"`
	}
	if err := DecodeArgs(args, &input); err != nil {
		return Result{}, fmt.Errorf("parse args: %w", err)
	}

	// Defense-in-depth: refuse a small set of high-confidence catastrophic
	// commands (recursive root/home deletion, disk overwrite, mkfs, fork bomb).
	// Returned as a normal Result (not a Go error) so the loop continues and the
	// model sees the refusal and can adjust, rather than the turn hard-failing.
	if bad, reason := isDangerousCommand(input.Command); bad {
		return Result{
			Title:  input.Command,
			Output: fmt.Sprintf("Refused to run: potentially destructive command (%s). If this is genuinely intended, run it yourself outside the agent.", reason),
		}, nil
	}

	timeout := 120 * time.Second
	if input.Timeout != nil {
		if *input.Timeout <= 0 {
			// An explicit 0 or negative runs without a deadline. Passing the
			// raw value into context.WithTimeout expired the context before
			// the command even started, so the caller saw an instant fake
			// "[command timed out]" for a command that never ran.
			timeout = 0
		} else {
			timeout = time.Duration(*input.Timeout) * time.Second
		}
	}

	cmdCtx, cancel := context.WithCancel(ctx)
	if timeout > 0 {
		cmdCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()

	// Use the OS-native shell so the tool works on every platform. On Windows
	// there is no "sh" by default (only installed via WSL/Git Bash/MSYS2), so a
	// hardcoded "sh -c" fails on every Windows call. cmd /c is always present.
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.CommandContext(cmdCtx, "cmd", "/c", input.Command)
	} else {
		cmd = exec.CommandContext(cmdCtx, "sh", "-c", input.Command)
	}
	cmd.Dir = tctx.SessionDir

	// Bound how long cmd.Run() can block after the context is cancelled or times
	// out. Without this, a command that spawns a background/daemon process (a dev
	// server, the Python sidecar, etc.) leaves the stdout pipe open, so cmd.Run()
	// waits for EOF forever even after the parent shell is killed — hanging the
	// tool and the whole agent loop. WaitDelay force-closes the pipes shortly
	// after cancellation; setProcessGroup (platform-specific) additionally kills
	// the whole process group so those children are stopped, not left orphaned
	// holding the pipe.
	cmd.WaitDelay = 10 * time.Second
	setProcessGroup(cmd)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	output := stdout.String()
	if stderr.Len() > 0 {
		output += "\n" + stderr.String()
	}

	// A failure has to be visible in the output. cmd.Run's error used to be
	// consulted only to spot a timeout, so a command that failed without
	// printing anything — a grep with no match, a script dying under set -e, a
	// build step failing quietly — returned an empty, success-shaped result,
	// and the model carried on as if the step had landed.
	if err != nil {
		var note string
		var exitErr *exec.ExitError
		switch {
		case cmdCtx.Err() == context.DeadlineExceeded:
			note = "[command timed out]"
		case cmdCtx.Err() == context.Canceled:
			note = "[command canceled before completing]"
		case errors.As(err, &exitErr):
			if code := exitErr.ExitCode(); code >= 0 {
				note = fmt.Sprintf("[exit status %d]", code)
			} else {
				// Killed by a signal: there is no exit code, but the
				// ProcessState names the signal.
				note = fmt.Sprintf("[command terminated: %v]", exitErr.ProcessState)
			}
		default:
			// The command never ran at all (shell missing, spawn failure).
			note = fmt.Sprintf("[command did not run: %v]", err)
		}
		if output == "" {
			output = note
		} else {
			output += "\n" + note
		}
	}

	// Cap the output keeping the tail: for build/test/log commands the end
	// carries the error summary and exit status, which is what the model needs.
	// Without this a single verbose command (npm install, go test -v, cat) can
	// dump tens of thousands of tokens that then ride along on every later step.
	output, truncated := TruncateOutput(output, KeepTail)

	// The gate cannot see a shell command write a file; it can see the file
	// afterwards. Recorded before the result returns, so a mutation still
	// running in this turn is decided against the post-command bytes.
	observeShell(ctx, tctx, input.Command)

	return Result{
		Title:     input.Command,
		Output:    output,
		Truncated: truncated,
	}, nil
}
