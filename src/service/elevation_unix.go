//go:build !windows

package service

import "os"

func isElevatedInstall() bool { return os.Geteuid() == 0 }
