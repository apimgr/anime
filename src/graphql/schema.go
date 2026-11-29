package graphql

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/apimgr/anime/src/anime"
	"github.com/apimgr/anime/src/common/i18n"
	coregraphql "github.com/graphql-go/graphql"
)

func NewSchema(service *anime.Service, translate func(string) string) (coregraphql.Schema, error) {
	quoteType := coregraphql.NewObject(coregraphql.ObjectConfig{Name: "Quote", Description: translate("graphql.type_descriptions.quote"), Fields: coregraphql.Fields{
		"anime":     &coregraphql.Field{Type: coregraphql.NewNonNull(coregraphql.String), Description: translate("graphql.field_descriptions.anime")},
		"character": &coregraphql.Field{Type: coregraphql.NewNonNull(coregraphql.String), Description: translate("graphql.field_descriptions.character")},
		"quote":     &coregraphql.Field{Type: coregraphql.NewNonNull(coregraphql.String), Description: translate("graphql.field_descriptions.quote")},
	}})
	queryType := coregraphql.NewObject(coregraphql.ObjectConfig{Name: "Query", Description: translate("graphql.type_descriptions.query"), Fields: coregraphql.Fields{
		"randomQuote": &coregraphql.Field{Type: quoteType, Description: translate("graphql.field_descriptions.random_quote"), Resolve: func(coregraphql.ResolveParams) (interface{}, error) {
			quote, ok := service.GetRandomQuoteRecord()
			if !ok {
				return nil, nil
			}
			return quote, nil
		}},
		"quotes": &coregraphql.Field{Type: coregraphql.NewList(coregraphql.NewNonNull(quoteType)), Description: translate("graphql.field_descriptions.quotes"), Args: coregraphql.FieldConfigArgument{
			"q":         &coregraphql.ArgumentConfig{Type: coregraphql.String, Description: translate("graphql.argument_descriptions.q")},
			"anime":     &coregraphql.ArgumentConfig{Type: coregraphql.String, Description: translate("graphql.argument_descriptions.anime")},
			"character": &coregraphql.ArgumentConfig{Type: coregraphql.String, Description: translate("graphql.argument_descriptions.character")},
		}, Resolve: func(params coregraphql.ResolveParams) (interface{}, error) {
			query, _ := params.Args["q"].(string)
			animeName, _ := params.Args["anime"].(string)
			character, _ := params.Args["character"].(string)
			return service.SearchQuotes(query, animeName, character), nil
		}},
	}})
	return coregraphql.NewSchema(coregraphql.SchemaConfig{Query: queryType})
}

func SchemaSDL() (string, error) {
	schema, err := NewSchema(nil, func(key string) string { return i18n.Translate("en", key) })
	if err != nil {
		return "", err
	}
	typeNames := []string{"Query", "Quote"}
	var output strings.Builder
	for _, name := range typeNames {
		object, ok := schema.Type(name).(*coregraphql.Object)
		if !ok {
			return "", fmt.Errorf("GraphQL object %s is missing", name)
		}
		if description := object.Description(); description != "" {
			fmt.Fprintf(&output, "%s\n", strconv.Quote(description))
		}
		fmt.Fprintf(&output, "type %s {\n", name)
		fields := object.Fields()
		fieldNames := make([]string, 0, len(fields))
		for fieldName := range fields {
			fieldNames = append(fieldNames, fieldName)
		}
		sort.Strings(fieldNames)
		for _, fieldName := range fieldNames {
			field := fields[fieldName]
			if field.Description != "" {
				fmt.Fprintf(&output, "  %s\n", strconv.Quote(field.Description))
			}
			fmt.Fprintf(&output, "  %s", fieldName)
			args := append([]*coregraphql.Argument(nil), field.Args...)
			sort.Slice(args, func(i, j int) bool { return args[i].Name() < args[j].Name() })
			if len(args) > 0 {
				output.WriteString("(\n")
				for _, arg := range args {
					if description := arg.Description(); description != "" {
						fmt.Fprintf(&output, "    %s\n", strconv.Quote(description))
					}
					fmt.Fprintf(&output, "    %s: %s\n", arg.Name(), arg.Type.String())
				}
				output.WriteString("  )")
			}
			fmt.Fprintf(&output, ": %s\n", field.Type.String())
		}
		output.WriteString("}\n\n")
	}
	return strings.TrimRight(output.String(), "\n") + "\n", nil
}
