package app

import (
	"context"
	"flag"
	"os"
	"testing"

	"github.com/apimgr/anime/src/config"
)

func TestRunRejectsMissingConfiguration(t *testing.T) {
	if err := Run(context.Background(), nil); err == nil {
		t.Fatal("Run() accepted a nil configuration")
	}
}

func TestRunRejectsMissingExecutableName(t *testing.T) {
	previousArgs := os.Args
	os.Args = nil
	t.Cleanup(func() { os.Args = previousArgs })
	if err := Run(context.Background(), &config.ServerConfig{}); err == nil {
		t.Fatal("Run() accepted an empty argument vector")
	}
}

func TestRunReturnsCommandLineParseErrors(t *testing.T) {
	previousArgs, previousFlags := os.Args, flag.CommandLine
	os.Args = []string{"anime"}
	flag.CommandLine = flag.NewFlagSet("anime-test", flag.ContinueOnError)
	t.Cleanup(func() {
		os.Args = previousArgs
		flag.CommandLine = previousFlags
	})
	err := Run(context.Background(), &config.ServerConfig{Arguments: []string{"--unknown-option"}})
	if err == nil {
		t.Fatal("Run() accepted an unknown command-line option")
	}
}

func TestIsRestartRequiredRejectsOtherErrors(t *testing.T) {
	if IsRestartRequired(os.ErrNotExist) {
		t.Fatal("IsRestartRequired() accepted an unrelated error")
	}
}
