//go:build !darwin

package update

// restartCommand runs the executable directly.
func restartCommand(target string) (string, []string) {
	return target, nil
}
