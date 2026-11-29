package theme

import "testing"

func TestGetThemePalette(t *testing.T) {
	if got := GetThemePalette("dark"); got.Background != "#282a36" || got.Primary != "#bd93f9" || got.Muted != "#939fcc" {
		t.Fatalf("dark palette = %#v", got)
	}
	if got := GetThemePalette("light"); got.Background != "#ffffff" || got.Primary != "#0969da" {
		t.Fatalf("light palette = %#v", got)
	}
	if got := GetThemePalette("unknown"); got != ThemePaletteDark {
		t.Fatalf("unknown theme should use dark palette, got %#v", got)
	}
}

func TestSystemThemeUsesColorFGBG(t *testing.T) {
	t.Setenv("COLORFGBG", "15;0")
	if !IsSystemDarkTheme() {
		t.Fatal("dark terminal background was not detected")
	}
	if GetTerminalPalette("system") != TerminalPaletteDark {
		t.Fatal("system theme did not select the dark terminal palette")
	}
	t.Setenv("COLORFGBG", "0;15")
	if IsSystemDarkTheme() {
		t.Fatal("light terminal background was not detected")
	}
	if GetTerminalPalette("auto") != TerminalPaletteLight {
		t.Fatal("auto theme did not select the light terminal palette")
	}
	t.Setenv("COLORFGBG", "")
	if !IsSystemDarkTheme() {
		t.Fatal("missing terminal theme information should fall back to dark")
	}
}
