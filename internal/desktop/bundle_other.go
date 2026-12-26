//go:build !darwin

package desktop

// ensureProjectBundle has no app bundle to clone off macOS: the shared
// runtime launches directly and desktop/main.js applies the project identity
// (window title, window icon, AppUserModelID) from the launch arguments.
func ensureProjectBundle(identity ProjectIdentity) (string, error) {
	return "", nil
}
