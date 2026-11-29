package graphql

import (
	"context"
	_ "embed"

	coregraphql "github.com/graphql-go/graphql"
)

//go:generate go run ./cmd/generate

//go:embed schema.graphql
var embeddedSchema string

func EmbeddedSchema() string {
	return embeddedSchema
}

func Execute(schema coregraphql.Schema, query string, ctx context.Context) *coregraphql.Result {
	return coregraphql.Do(coregraphql.Params{Schema: schema, RequestString: query, Context: ctx})
}
