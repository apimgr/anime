package swagger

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
	writeSwaggerPalette(&css, ".swagger-ui.theme-dark, .swagger-ui.theme-auto", theme.ThemePaletteDark)
	writeSwaggerPalette(&css, ".swagger-ui.theme-light", theme.ThemePaletteLight)
	css.WriteString("@media (prefers-color-scheme: light) {\n")
	writeSwaggerPalette(&css, ".swagger-ui.theme-auto", theme.ThemePaletteLight)
	css.WriteString("}\n")
	return []byte(css.String())
}

func writeSwaggerPalette(css *strings.Builder, selector string, palette theme.ThemePalette) {
	fmt.Fprintf(css, "%s { background: %s; color: %s; }\n", selector, palette.Background, palette.Foreground)
	fmt.Fprintf(css, "%s .topbar { background: %s; }\n", selector, palette.SurfaceAlt)
	fmt.Fprintf(css, "%s .info .title, %s .opblock-tag { color: %s; }\n", selector, selector, palette.Foreground)
	fmt.Fprintf(css, "%s input, %s textarea, %s select { background: %s; color: %s; border-color: %s; }\n", selector, selector, selector, palette.Surface, palette.Foreground, palette.Border)
	fmt.Fprintf(css, "%s .btn { background: %s; color: %s; border-color: %s; }\n", selector, palette.Surface, palette.Foreground, palette.Primary)
}
