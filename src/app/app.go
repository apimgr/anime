package app

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/apimgr/anime/src/config"
	appruntime "github.com/apimgr/anime/src/runtime"
)

// Run owns command dispatch and the server lifecycle after config.Load has resolved startup options.
func Run(ctx context.Context, cfg *config.ServerConfig) error {
	if cfg == nil {
		return errors.New("application configuration is required")
	}
	if len(os.Args) == 0 {
		return errors.New("application executable name is required")
	}
	os.Args = append([]string{os.Args[0]}, cfg.Arguments...)
	appruntime.SetBuildMetadata(cfg.Version, cfg.CommitID, cfg.BuildEpoch, cfg.OfficialSite)
	if appruntime.HandleWindowsService() {
		return nil
	}
	appruntime.PrepareCommandLine()
	appruntime.RegisterFlags()
	if err := flag.CommandLine.Parse(os.Args[1:]); err != nil {
		return fmt.Errorf("parse application command: %w", err)
	}
	runtimeConfig, shouldRun := appruntime.Bootstrap()
	if !shouldRun {
		return nil
	}
	return appruntime.Run(ctx, runtimeConfig)
}

// IsRestartRequired reports whether a staged update requires a privileged restart.
func IsRestartRequired(err error) bool {
	return appruntime.IsRestartRequired(err)
}
