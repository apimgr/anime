package config

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/apimgr/anime/src/paths"
)

// Load parses command-line options and resolves the initial configuration and data paths.
// File-backed configuration is loaded later by app.Run after startup has established paths.
func Load(args []string) (*ServerConfig, error) {
	arguments := normalizeUpdateArgs(args)
	flags := flag.NewFlagSet("anime", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var configDir, dataDir, cacheDir, logsDir, backupDir, pidFile, address, port, baseURL string
	var version, status, help, debug, daemonize, i2p bool
	var color, language, shell, service, maintenance, mode, update string
	flags.StringVar(&configDir, "config", "", "Configuration directory")
	flags.StringVar(&dataDir, "data", "", "Data directory")
	flags.StringVar(&cacheDir, "cache", "", "Cache directory")
	flags.StringVar(&logsDir, "log", "", "Log directory")
	flags.StringVar(&backupDir, "backup", "", "Backup directory")
	flags.StringVar(&pidFile, "pid", "", "PID file path")
	flags.StringVar(&address, "address", "", "Server address")
	flags.StringVar(&port, "port", "", "Server port")
	flags.StringVar(&baseURL, "baseurl", "", "URL path prefix")
	flags.BoolVar(&version, "version", false, "Print version information")
	flags.BoolVar(&version, "v", false, "Print version information")
	flags.BoolVar(&status, "status", false, "Check service status")
	flags.BoolVar(&help, "help", false, "Show help")
	flags.BoolVar(&help, "h", false, "Show help")
	flags.BoolVar(&debug, "debug", false, "Enable debug mode")
	flags.BoolVar(&daemonize, "daemon", false, "Run in the background")
	flags.StringVar(&color, "color", "auto", "Color output")
	flags.StringVar(&language, "lang", "en", "Display language")
	flags.StringVar(&shell, "shell", "", "Print shell completions")
	flags.StringVar(&service, "service", "", "Service command")
	flags.BoolVar(&i2p, "i2p", false, "Enable or disable I2P")
	flags.StringVar(&maintenance, "maintenance", "", "Maintenance command")
	flags.StringVar(&mode, "mode", "", "Application mode")
	flags.StringVar(&update, "update", "", "Update command")
	flags.Bool("include-data", false, "Include data in a maintenance backup")
	flags.Bool("include-ssl", false, "Include SSL material in a maintenance backup")
	if err := flags.Parse(arguments); err != nil {
		return nil, fmt.Errorf("parse command-line options: %w", err)
	}

	directories := paths.ResolveDefaultDirectories("anime")
	if configDir == "" {
		configDir = os.Getenv("CONFIG_DIR")
	}
	if dataDir == "" {
		dataDir = os.Getenv("DATA_DIR")
	}
	if logsDir == "" {
		logsDir = os.Getenv("LOG_DIR")
	}
	if backupDir == "" {
		backupDir = os.Getenv("BACKUP_DIR")
	}
	if cacheDir == "" {
		cacheDir = os.Getenv("CACHE_DIR")
	}
	for _, override := range []struct {
		value  string
		target *string
	}{
		{configDir, &directories.Config},
		{dataDir, &directories.Data},
		{cacheDir, &directories.Cache},
		{logsDir, &directories.Logs},
		{backupDir, &directories.Backup},
		{pidFile, &directories.PID},
	} {
		if override.value == "" {
			continue
		}
		clean, err := paths.SafeDirPath(override.value, ".")
		if err != nil {
			return nil, fmt.Errorf("invalid directory override %q: %w", override.value, err)
		}
		*override.target = clean
	}
	if dataDir != "" {
		directories.DB = filepath.Join(directories.Data, "db")
	}

	cfg := DefaultConfig()
	cfg.Arguments = arguments
	cfg.ConfigDir = directories.Config
	cfg.DataDir = directories.Data
	cfg.CommandLine = CLIOptions{
		Address: address, Port: port, BaseURL: baseURL,
		ConfigDir: directories.Config, DataDir: directories.Data,
		CacheDir: directories.Cache, LogsDir: directories.Logs,
		BackupDir: directories.Backup, PIDFile: directories.PID,
		Color: color, Language: language, Shell: shell,
		Service: service, Maintenance: maintenance, Mode: mode, Update: update,
		Version: version, Status: status, Help: help, Debug: debug,
		Daemonize: daemonize, I2P: i2p,
	}
	return cfg, nil
}

func normalizeUpdateArgs(args []string) []string {
	result := make([]string, 0, len(args))
	for index, argument := range args {
		if argument == "--update" && (index+1 == len(args) || strings.HasPrefix(args[index+1], "-")) {
			result = append(result, "--update=yes")
		} else {
			result = append(result, argument)
		}
	}
	return result
}
