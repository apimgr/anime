package main

import (
	"errors"
	"os"
	"strings"

	"github.com/apimgr/anime/src/common/i18n"
	"gopkg.in/yaml.v3"
)

type cliLocalizedError struct {
	key     string
	values  map[string]string
	message string
}

func (e cliLocalizedError) Error() string { return e.message }

func cliText(language, key string) string {
	return i18n.Translate(language, "cli."+key)
}

func cliTextFormat(language, key string, values map[string]string) string {
	return i18n.TranslateFormat(language, "cli."+key, values)
}

func cliQuoteCount(language string, count int) string {
	return i18n.TranslatePlural(language, "cli.tui_quote_count", count)
}

func cliError(language, key string, values map[string]string) error {
	if values == nil {
		values = map[string]string{}
	}
	copyValues := make(map[string]string, len(values))
	for name, value := range values {
		copyValues[name] = value
	}
	return cliLocalizedError{key: key, values: copyValues, message: cliTextFormat(language, "error."+key, copyValues)}
}

func cliErrorKey(err error) string {
	var localized cliLocalizedError
	if errors.As(err, &localized) {
		return localized.key
	}
	return ""
}

func cliErrorValue(err error, key string) string {
	var localized cliLocalizedError
	if errors.As(err, &localized) {
		return localized.values[key]
	}
	return ""
}

func cliLanguageFromArgs(args []string) string {
	value := ""
	configName := ""
	for index := 0; index < len(args); index++ {
		if strings.HasPrefix(args[index], "--lang=") {
			value = strings.TrimPrefix(args[index], "--lang=")
		} else if args[index] == "--lang" && index+1 < len(args) {
			value = args[index+1]
		} else if strings.HasPrefix(args[index], "--config=") {
			configName = strings.TrimPrefix(args[index], "--config=")
		} else if args[index] == "--config" && index+1 < len(args) {
			configName = args[index+1]
		}
	}
	if value != "" && value != "auto" {
		if canonical, ok := i18n.CanonicalLanguage(value); ok {
			return canonical
		}
		return "en"
	}
	if configured := cliConfiguredLanguage(configName); configured != "" {
		if canonical, ok := i18n.CanonicalLanguage(configured); ok {
			return canonical
		}
	}
	value = os.Getenv("LC_ALL")
	if value == "" {
		value = os.Getenv("LANG")
	}
	if canonical, ok := i18n.CanonicalLanguage(value); ok {
		return canonical
	}
	return "en"
}

func cliConfiguredLanguage(configName string) string {
	path, _, err := cliDirectories()
	if err != nil {
		return ""
	}
	if configName != "" {
		path, err = resolveCLIConfigPath(path, configName)
		if err != nil {
			return ""
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var config struct {
		Lang string `yaml:"lang"`
	}
	if yaml.Unmarshal(data, &config) != nil {
		return ""
	}
	return config.Lang
}

func resolveCLILanguage(flagLanguage, configLanguage string) string {
	value := flagLanguage
	if value == "" || value == "auto" {
		value = configLanguage
	}
	if value == "" || value == "auto" {
		value = os.Getenv("LC_ALL")
		if value == "" {
			value = os.Getenv("LANG")
		}
	}
	if canonical, ok := i18n.CanonicalLanguage(value); ok {
		return canonical
	}
	return "en"
}

func cliFlagParseError(language string, err error) error {
	message := err.Error()
	if flag, found := strings.CutPrefix(message, "flag provided but not defined: "); found {
		return cliError(language, "unknown_flag", map[string]string{"flag": flag})
	}
	if flag, found := strings.CutPrefix(message, "flag needs an argument: "); found {
		return cliError(language, "flag_needs_value", map[string]string{"flag": flag})
	}
	return cliError(language, "flag_parse", map[string]string{"details": message})
}

func cliLanguageOrDefault(languages []string) string {
	if len(languages) > 0 && languages[0] != "" {
		return languages[0]
	}
	return "en"
}
