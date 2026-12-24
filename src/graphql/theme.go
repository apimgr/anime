package graphql

import (
	"fmt"
	"strings"

	"github.com/apimgr/anime/src/common/theme"
)

func ThemePalette(mode string) theme.ThemePalette {
	return theme.GetThemePalette(mode)
}

func ThemeClass(mode string) string {
	if mode != "dark" && mode != "light" && mode != "auto" {
		mode = "dark"
	}
	return "theme-" + mode
}

func ThemeCSS() []byte {
	var css strings.Builder
	writeGraphQLPalette(&css, ".graphiql-container.theme-dark, .graphiql-container.theme-auto", theme.ThemePaletteDark)
	writeGraphQLPalette(&css, ".graphiql-container.theme-light", theme.ThemePaletteLight)
	css.WriteString("@media (prefers-color-scheme: light) {\n")
	writeGraphQLPalette(&css, ".graphiql-container.theme-auto", theme.ThemePaletteLight)
	css.WriteString("}\n")
	return []byte(css.String())
}

func writeGraphQLPalette(css *strings.Builder, selector string, palette theme.ThemePalette) {
	fmt.Fprintf(css, "%s { background: %s; color: %s; }\n", selector, palette.Background, palette.Foreground)
	fmt.Fprintf(css, "%s .CodeMirror { background: %s; color: %s; }\n", selector, palette.Background, palette.Foreground)
	fmt.Fprintf(css, "%s .CodeMirror-gutters { background: %s; border-inline-end-color: %s; }\n", selector, palette.SurfaceAlt, palette.Border)
	fmt.Fprintf(css, "%s button, %s select { background: %s; color: %s; border-color: %s; }\n", selector, selector, palette.Surface, palette.Foreground, palette.Border)
}
