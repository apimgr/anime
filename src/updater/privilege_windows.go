//go:build windows

package updater

// StartedElevated reports that Windows service updates require an explicit elevated action.
func StartedElevated() bool { return false }
