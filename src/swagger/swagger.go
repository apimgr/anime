package swagger

import (
	_ "embed"
	"encoding/json"
	"net/http"
)

//go:embed openapi.json
var embeddedOpenAPI []byte

//go:generate go run ./cmd/generate

// Document returns the generated OpenAPI contract translated for the request language.
func Document(languages ...string) map[string]interface{} {
	language := "en"
	if len(languages) > 0 && languages[0] != "" {
		language = languages[0]
	}
	var document map[string]interface{}
	if err := json.Unmarshal(embeddedOpenAPI, &document); err != nil {
		return Generate()
	}
	return translateOpenAPIDocument(document, language)
}

func WriteDocument(w http.ResponseWriter, language string) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	return json.NewEncoder(w).Encode(Document(language))
}
