package graphql

import "testing"

func TestGeneratedSchemaMatchesCode(t *testing.T) {
	want, err := SchemaSDL()
	if err != nil {
		t.Fatal(err)
	}
	if got := EmbeddedSchema(); got != want {
		t.Fatal("generated GraphQL schema is stale; run go generate ./src/graphql")
	}
}
