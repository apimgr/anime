package graphql

import "github.com/apimgr/anime/src/common/theme"

func ThemePalette(mode string) theme.ThemePalette {
	return theme.GetThemePalette(mode)
}
