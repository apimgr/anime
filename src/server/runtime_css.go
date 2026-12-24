package server

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/apimgr/anime/src/config"
	graphqlui "github.com/apimgr/anime/src/graphql"
	"github.com/apimgr/anime/src/swagger"
)

func (s *Server) runtimeCSS() []byte {
	settings := config.DefaultConfig().Notify.WebUI
	if s.cfg != nil {
		settings = s.cfg.Notify.WebUI
	}
	if settings.Duration < 0 {
		settings.Duration = 0
	}
	if settings.WarningDuration < 0 {
		settings.WarningDuration = 0
	}
	content := fmt.Sprintf("@layer tokens {\n  :root {\n    --toast-duration: %ds;\n    --toast-duration-warning: %ds;\n  }\n}\n", settings.Duration, settings.WarningDuration)
	return []byte(content + accentRuntimeCSS(s.webUIAccent()))
}

func (s *Server) webUIAccent() string {
	if s.cfg == nil {
		return ""
	}
	return s.cfg.WebUI.Accent
}

func accentRuntimeCSS(value string) string {
	red, green, blue, ok := parseAccent(value)
	if !ok {
		return ""
	}
	darkRed, darkGreen, darkBlue := contrastAccent(red, green, blue, 40, 42, 54, true)
	lightRed, lightGreen, lightBlue := contrastAccent(red, green, blue, 255, 255, 255, false)
	darkColor := fmt.Sprintf("#%02x%02x%02x", darkRed, darkGreen, darkBlue)
	lightColor := fmt.Sprintf("#%02x%02x%02x", lightRed, lightGreen, lightBlue)
	return fmt.Sprintf("@layer tokens {\n  :root {\n    --color-primary: %s;\n    --color-primary-bg: rgba(%d, %d, %d, 0.15);\n  }\n  html.theme-light {\n    --color-primary: %s;\n    --color-primary-bg: rgba(%d, %d, %d, 0.12);\n  }\n  @media (prefers-color-scheme: light) {\n    html.theme-auto {\n      --color-primary: %s;\n      --color-primary-bg: rgba(%d, %d, %d, 0.12);\n    }\n  }\n}\n", darkColor, darkRed, darkGreen, darkBlue, lightColor, lightRed, lightGreen, lightBlue, lightColor, lightRed, lightGreen, lightBlue)
}

func parseAccent(value string) (uint8, uint8, uint8, bool) {
	if len(value) != 7 || value[0] != '#' {
		return 0, 0, 0, false
	}
	var channels [3]uint8
	for index := range channels {
		parsed, err := strconv.ParseUint(value[1+index*2:3+index*2], 16, 8)
		if err != nil {
			return 0, 0, 0, false
		}
		channels[index] = uint8(parsed)
	}
	return channels[0], channels[1], channels[2], true
}

func contrastAccent(red, green, blue, backgroundRed, backgroundGreen, backgroundBlue uint8, lighten bool) (uint8, uint8, uint8) {
	if contrastRatio(red, green, blue, backgroundRed, backgroundGreen, backgroundBlue) >= 4.5 {
		return red, green, blue
	}
	hue, saturation, lightness := rgbToHSL(red, green, blue)
	direction := -0.01
	if lighten {
		direction = 0.01
	}
	for step := 1; step <= 100; step++ {
		adjustedLightness := math.Max(0, math.Min(1, lightness+float64(step)*direction))
		adjustedRed, adjustedGreen, adjustedBlue := hslToRGB(hue, saturation, adjustedLightness)
		if contrastRatio(adjustedRed, adjustedGreen, adjustedBlue, backgroundRed, backgroundGreen, backgroundBlue) >= 4.5 {
			return adjustedRed, adjustedGreen, adjustedBlue
		}
	}
	return red, green, blue
}

func contrastRatio(red, green, blue, backgroundRed, backgroundGreen, backgroundBlue uint8) float64 {
	left := relativeLuminance(red, green, blue)
	right := relativeLuminance(backgroundRed, backgroundGreen, backgroundBlue)
	if left < right {
		left, right = right, left
	}
	return (left + 0.05) / (right + 0.05)
}

func relativeLuminance(red, green, blue uint8) float64 {
	linear := func(value uint8) float64 {
		channel := float64(value) / 255
		if channel <= 0.04045 {
			return channel / 12.92
		}
		return math.Pow((channel+0.055)/1.055, 2.4)
	}
	return 0.2126*linear(red) + 0.7152*linear(green) + 0.0722*linear(blue)
}

func rgbToHSL(red, green, blue uint8) (float64, float64, float64) {
	r, g, b := float64(red)/255, float64(green)/255, float64(blue)/255
	maximum := math.Max(r, math.Max(g, b))
	minimum := math.Min(r, math.Min(g, b))
	delta := maximum - minimum
	lightness := (maximum + minimum) / 2
	if delta == 0 {
		return 0, 0, lightness
	}
	saturation := delta / (1 - math.Abs(2*lightness-1))
	var hue float64
	switch maximum {
	case r:
		hue = math.Mod((g-b)/delta, 6)
	case g:
		hue = (b-r)/delta + 2
	default:
		hue = (r-g)/delta + 4
	}
	hue *= 60
	if hue < 0 {
		hue += 360
	}
	return hue, saturation, lightness
}

func hslToRGB(hue, saturation, lightness float64) (uint8, uint8, uint8) {
	chroma := (1 - math.Abs(2*lightness-1)) * saturation
	x := chroma * (1 - math.Abs(math.Mod(hue/60, 2)-1))
	m := lightness - chroma/2
	var red, green, blue float64
	switch {
	case hue < 60:
		red, green = chroma, x
	case hue < 120:
		red, green = x, chroma
	case hue < 180:
		green, blue = chroma, x
	case hue < 240:
		green, blue = x, chroma
	case hue < 300:
		red, blue = x, chroma
	default:
		red, blue = chroma, x
	}
	toByte := func(value float64) uint8 { return uint8(math.Round((value + m) * 255)) }
	return toByte(red), toByte(green), toByte(blue)
}

func (s *Server) runtimeCSSStamp() string {
	digest := sha256.Sum256(s.runtimeCSS())
	return assetStamp() + "-" + hex.EncodeToString(digest[:8])
}

func (s *Server) runtimeCSSURL() string {
	return "/static/css/runtime.css?v=" + s.runtimeCSSStamp()
}

func (s *Server) themeCSS(name string) []byte {
	switch name {
	case "swagger-theme.css":
		return swagger.ThemeCSS()
	case "graphql-theme.css":
		return graphqlui.ThemeCSS()
	default:
		return nil
	}
}

func (s *Server) themeCSSURL(name string) string {
	return "/static/css/" + name + "?v=" + s.generatedCSSStamp(s.themeCSS(name))
}

func (s *Server) generatedCSSStamp(content []byte) string {
	digest := sha256.Sum256(content)
	return assetStamp() + "-" + hex.EncodeToString(digest[:8])
}

func (s *Server) handleThemeCSS(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/static/css/")
	content := s.themeCSS(name)
	if content == nil {
		http.NotFound(w, r)
		return
	}
	serveGeneratedCSS(w, r, content, s.generatedCSSStamp(content))
}

func (s *Server) handleRuntimeCSS(w http.ResponseWriter, r *http.Request) {
	content := s.runtimeCSS()
	serveGeneratedCSS(w, r, content, s.runtimeCSSStamp())
}

func serveGeneratedCSS(w http.ResponseWriter, r *http.Request, content []byte, stamp string) {
	digest := sha256.Sum256(content)
	etag := `"` + hex.EncodeToString(digest[:]) + `"`
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("ETag", etag)
	if strings.TrimSpace(r.URL.Query().Get("v")) == stamp {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-cache")
	}
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	if r.Method != http.MethodHead {
		_, _ = w.Write(content)
	}
}
