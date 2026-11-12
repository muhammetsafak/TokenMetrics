//go:build darwin

package update

// restartCommand opens the bundle as a new instance; LaunchServices detaches
// it from this process.
func restartCommand(target string) (string, []string) {
	return "open", []string{"-n", target}
}
