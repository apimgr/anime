//go:build windows

package privilege

import "errors"

// EnsureServiceAccount is not needed because the Windows service manager supplies a virtual account.
func EnsureServiceAccount(string) (int, int, error) {
	return 0, 0, errors.New("Windows virtual service accounts are provisioned by the service manager")
}

// ChownTree is not applicable on Windows.
func ChownTree(string, int, int) error { return nil }

// Drop is not applicable to Windows virtual service accounts.
func Drop(int, int, string) error { return nil }

// RemoveServiceAccount is unnecessary for the Windows virtual service account.
func ServiceAccountWasCreated(string) bool { return false }
func RemoveServiceAccount(string) error    { return nil }
