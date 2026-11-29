package main

import (
	"log"
	"os"

	"github.com/apimgr/anime/src/graphql"
)

func main() {
	schema, err := graphql.SchemaSDL()
	if err != nil {
		log.Fatal(err)
	}
	if err := os.WriteFile("schema.graphql", []byte(schema), 0o644); err != nil {
		log.Fatal(err)
	}
}
