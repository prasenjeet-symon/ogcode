//go:build darwin

package desktop

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

// ensureProjectBundle gives the project its own Electron.app clone so macOS
// treats it as a separate app: "ogcode — <project>" as its own Dock tile,
// menu-bar and Cmd-Tab entry (distinct bundle identifier) carrying the
// project-coloured icon. The clone is APFS-cloned where possible, so the
// ~250 MB framework shares blocks with the shared runtime instead of copying
// it. An existing bundle is patched in place (idempotent), never re-cloned.
func ensureProjectBundle(identity ProjectIdentity) (string, error) {
	bundle := projectBundleDir(identity.AssetsDir)
	exe := filepath.Join(bundle, "Contents", "MacOS", "Electron")
	if _, err := os.Stat(exe); err != nil {
		if !os.IsNotExist(err) {
			return "", fmt.Errorf("inspect project bundle %s: %w", bundle, err)
		}
		shared, err := ExecutablePath()
		if err != nil {
			return "", err
		}
		// <runtime>/Electron.app/Contents/MacOS/Electron -> <runtime>/Electron.app
		src := filepath.Dir(filepath.Dir(filepath.Dir(shared)))
		if err := cloneAppBundle(src, bundle); err != nil {
			return "", fmt.Errorf("clone desktop runtime into %s: %w", bundle, err)
		}
	}
	icns, err := os.ReadFile(identity.IconICNS)
	if err != nil {
		return "", fmt.Errorf("read project icon: %w", err)
	}
	bundleID := brandBundleID + "." + identity.ID
	if err := patchBundleIdentity(bundle, identity.DisplayName, bundleID, brandIconFile, icns); err != nil {
		return "", fmt.Errorf("brand project bundle %s: %w", bundle, err)
	}
	return exe, nil
}

// cloneAppBundle copies the shared runtime bundle into a project's identity
// directory. It clones into a temp sibling and renames it into place, so a
// concurrent launch never sees a half-copied bundle.
func cloneAppBundle(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp-" + strconv.Itoa(os.Getpid())
	_ = os.RemoveAll(tmp)
	if err := cloneTree(src, tmp); err != nil {
		_ = os.RemoveAll(tmp)
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.RemoveAll(tmp)
		if _, statErr := os.Stat(dst); statErr == nil {
			return nil // another launch installed the bundle first
		}
		return err
	}
	return nil
}

// cloneTree reproduces src at dst: directories as directories, symlinks as
// symlinks, and regular files clonefile(2) where the filesystem supports it
// (APFS shares the blocks), falling back to a plain copy otherwise.
func cloneTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		info, err := d.Info()
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		}
		if d.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		if !info.Mode().IsRegular() {
			return nil // sockets, devices: nothing to copy
		}
		if err := unix.Clonefile(p, target, 0); err == nil {
			return nil
		}
		return copyFileContents(p, target, info.Mode().Perm())
	})
}

func copyFileContents(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
