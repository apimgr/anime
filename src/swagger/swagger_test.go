package swagger

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestGeneratedOpenAPIMatchesAnnotations(t *testing.T) {
	want, err := json.MarshalIndent(Generate(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if !bytes.Equal(embeddedOpenAPI, want) {
		t.Fatal("generated OpenAPI document is stale; run go generate ./src/swagger")
	}
}
