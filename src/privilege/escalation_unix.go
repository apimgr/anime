//go:build !windows

package privilege

import (
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"runtime"
	"strings"
)

// CanEscalate reports whether a supported elevation tool and administrator group are available.
func CanEscalate() bool {
	current, err := user.Current()
	if err != nil {
		return false
	}
	groupIDs, err := current.GroupIds()
	if err != nil {
		return false
	}
	allowed := map[string]bool{"sudo": true, "wheel": true}
	if runtime.GOOS == "darwin" {
		allowed["admin"] = true
	}
	member := false
	for _, id := range groupIDs {
		group, lookupErr := user.LookupGroupId(id)
		if lookupErr == nil && allowed[group.Name] {
			member = true
			break
		}
	}
	if !member {
		return false
	}
	for _, command := range escalationCommands() {
		if _, err := exec.LookPath(command); err == nil {
			return true
		}
	}
	return false
}

// Elevate re-executes the current command using the first available OS elevation tool.
func Elevate(args []string) error {
	executable, err := os.Executable()
	if err != nil {
		return err
	}
	for _, command := range escalationCommands() {
		path, lookupErr := exec.LookPath(command)
		if lookupErr != nil {
			continue
		}
		if command == "osascript" {
			commandLine := shellQuote(executable)
			for _, argument := range args {
				commandLine += " " + shellQuote(argument)
			}
			appleScript := `do shell script "` + strings.ReplaceAll(strings.ReplaceAll(commandLine, `\`, `\\`), `"`, `\"`) + `" with administrator privileges`
			process := exec.Command(path, "-e", appleScript)
			process.Stdin = os.Stdin
			process.Stdout = os.Stdout
			process.Stderr = os.Stderr
			if err := process.Run(); err != nil {
				return fmt.Errorf("run elevated command with osascript: %w", err)
			}
			return nil
		}
		commandArgs := make([]string, 0, len(args)+1)
		switch command {
		case "sudo":
			commandArgs = append(commandArgs, "--", executable)
		case "doas":
			commandArgs = append(commandArgs, executable)
		case "pkexec":
			commandArgs = append(commandArgs, executable)
		case "osascript":
			continue
		}
		commandArgs = append(commandArgs, args...)
		process := exec.Command(path, commandArgs...)
		process.Stdin = os.Stdin
		process.Stdout = os.Stdout
		process.Stderr = os.Stderr
		if err := process.Run(); err != nil {
			return fmt.Errorf("run elevated command with %s: %w", command, err)
		}
		return nil
	}
	return fmt.Errorf("no supported privilege escalation tool is available")
}

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'" }

func escalationCommands() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{"sudo", "osascript"}
	case "openbsd":
		return []string{"doas", "sudo"}
	case "linux":
		return []string{"sudo", "pkexec", "doas"}
	default:
		return []string{"doas", "sudo"}
	}
}
