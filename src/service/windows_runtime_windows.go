//go:build windows

package service

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/windows/svc"
)

const childMarker = "ANIME_WINDOWS_SERVICE_CHILD"

// RunWindowsServiceIfAppropriate runs the SCM host when this executable is a service.
func RunWindowsServiceIfAppropriate() (bool, error) {
	if os.Getenv(childMarker) == "1" {
		return false, nil
	}
	isService, err := svc.IsWindowsService()
	if err != nil {
		return false, err
	}
	if !isService {
		return false, nil
	}
	if err := svc.Run(appName, windowsService{}); err != nil {
		return true, fmt.Errorf("run Windows service: %w", err)
	}
	return true, nil
}

type windowsService struct{}

func (windowsService) Execute(_ []string, requests <-chan svc.ChangeRequest, statuses chan<- svc.Status) (bool, uint32) {
	statuses <- svc.Status{State: svc.StartPending}
	executable, err := os.Executable()
	if err != nil {
		return false, 1
	}
	command := exec.Command(executable)
	command.Env = append(os.Environ(), childMarker+"=1")
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if err := command.Start(); err != nil {
		return false, 1
	}
	done := make(chan error, 1)
	go func() { done <- command.Wait() }()
	statuses <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case <-done:
			return false, 0
		case request := <-requests:
			switch request.Cmd {
			case svc.Interrogate:
				statuses <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
			case svc.Stop, svc.Shutdown:
				statuses <- svc.Status{State: svc.StopPending}
				if err := command.Process.Signal(os.Interrupt); err != nil {
					_ = command.Process.Kill()
				}
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				select {
				case <-done:
				case <-ctx.Done():
					_ = command.Process.Kill()
					<-done
				}
				cancel()
				return false, 0
			}
		}
	}
}
