package main

import (
	"context"
	"log"
	"os"

	"github.com/apimgr/anime/src/app"
	"github.com/apimgr/anime/src/config"
)

func main() {
	cfg, err := config.Load(os.Args[1:])
	if err != nil {
		log.Fatalf("Load application options: %v", err)
	}
	cfg.Version = Version
	cfg.CommitID = CommitID
	cfg.BuildEpoch = BuildEpoch
	cfg.OfficialSite = OfficialSite
	if err := app.Run(context.Background(), cfg); err != nil {
		if app.IsRestartRequired(err) {
			os.Exit(75)
		}
		log.Fatalf("Server failed: %v", err)
	}
}
