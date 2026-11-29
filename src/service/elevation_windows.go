//go:build windows

package service

import "golang.org/x/sys/windows"

func isElevatedInstall() bool {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	return token.IsElevated()
}
