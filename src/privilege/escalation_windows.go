//go:build windows

package privilege

import (
	"fmt"
	"os"
	"strings"

	"golang.org/x/sys/windows"
)

// CanEscalate reports whether the current Windows token belongs to Administrators.
func CanEscalate() bool {
	token, err := windows.OpenCurrentProcessToken()
	if err != nil {
		return false
	}
	defer token.Close()
	sid, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil {
		return false
	}
	member, err := token.IsMember(sid)
	return err == nil && member
}

// Elevate re-executes the command through the Windows UAC consent prompt.
func Elevate(args []string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	arguments := make([]string, 0, len(args))
	for _, argument := range args {
		arguments = append(arguments, windows.EscapeArg(argument))
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(executable)
	argString, _ := windows.UTF16PtrFromString(strings.Join(arguments, " "))
	directory, _ := windows.UTF16PtrFromString(cwd)
	if err := windows.ShellExecute(0, verb, file, argString, directory, windows.SW_NORMAL); err != nil {
		return fmt.Errorf("UAC elevation failed: %w", err)
	}
	return nil
}
