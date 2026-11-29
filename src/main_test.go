package main

import (
	"flag"
	"os"
	"testing"

	appruntime "github.com/apimgr/anime/src/runtime"
)

func TestMainReturnsAfterShellCompletion(t *testing.T) {
	previousArgs := os.Args
	os.Args = []string{"anime", "--shell", "bash"}
	t.Cleanup(func() { os.Args = previousArgs })
	flag.CommandLine = flag.NewFlagSet("anime", flag.ContinueOnError)
	appruntime.PrepareCommandLine()
	appruntime.RegisterFlags()
	flag.Parse()
	if _, shouldRun := appruntime.Bootstrap(); shouldRun {
		t.Fatal("shell completion unexpectedly entered server runtime")
	}
}
