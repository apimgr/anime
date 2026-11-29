package main

import (
	"encoding/json"
	"log"
	"os"

	"github.com/apimgr/anime/src/swagger"
)

func main() {
	document, err := json.MarshalIndent(swagger.Generate(), "", "  ")
	if err != nil {
		log.Fatal(err)
	}
	document = append(document, '\n')
	if err := os.WriteFile("openapi.json", document, 0o644); err != nil {
		log.Fatal(err)
	}
}
