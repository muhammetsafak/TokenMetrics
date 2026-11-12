//go:build !darwin

package update

// targetFromExecutable returns the executable itself: Windows and Linux
// update a single file.
func targetFromExecutable(exe string) (string, error) {
	return exe, nil
}
