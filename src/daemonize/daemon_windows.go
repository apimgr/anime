//go:build windows

package daemonize

import (
	"fmt"
	"os"
)

// Start keeps Windows processes in the foreground; Windows services should
// be installed through the service manager.
func Start(_ []string) (child bool, childPID int, err error) {
	fmt.Fprintln(os.Stderr, "Warning: --daemon is not supported on Windows")
	fmt.Fprintln(os.Stderr, "Use --service --install for Windows Service (it also enables and starts it)")
	return true, os.Getpid(), nil
}
