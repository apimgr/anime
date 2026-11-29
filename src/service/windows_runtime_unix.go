//go:build !windows

package service

// RunWindowsServiceIfAppropriate is a no-op outside Windows.
func RunWindowsServiceIfAppropriate() (bool, error) { return false, nil }
