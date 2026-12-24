package main

import (
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	commonoutput "github.com/apimgr/anime/src/common/output"
	"github.com/apimgr/anime/src/updater"
	"golang.org/x/term"
	"gopkg.in/yaml.v3"
)

var (
	Version      = "dev"
	CommitID     = "unknown"
	BuildEpoch   = "0"
	OfficialSite = ""
)

const projectName = "anime"

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "%s: %v\n", filepath.Base(os.Args[0]), err)
		os.Exit(1)
	}
}

func run(args []string, out, errOut io.Writer) (runErr error) {
	preLanguage := cliLanguageFromArgs(args)
	fs := flag.NewFlagSet(filepath.Base(os.Args[0]), flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	serverURL := fs.String("server", "", cliText(preLanguage, "flag_server"))
	if strings.TrimSpace(OfficialSite) != "" {
		fs.Lookup("server").Usage += " (default: " + strings.TrimSpace(OfficialSite) + ")"
	}
	tokenFlag := fs.String("token", "", cliText(preLanguage, "flag_token"))
	tokenFileFlag := fs.String("token-file", "", cliText(preLanguage, "flag_token_file"))
	configName := fs.String("config", "", cliText(preLanguage, "flag_config"))
	output := fs.String("output", "", cliText(preLanguage, "flag_output"))
	fs.StringVar(output, "format", "", cliText(preLanguage, "flag_format"))
	showVersion := fs.Bool("version", false, cliText(preLanguage, "flag_version"))
	fs.BoolVar(showVersion, "v", false, cliText(preLanguage, "flag_version"))
	help := fs.Bool("help", false, cliText(preLanguage, "flag_help"))
	fs.BoolVar(help, "h", false, cliText(preLanguage, "flag_help"))
	debug := fs.Bool("debug", false, cliText(preLanguage, "flag_debug"))
	color := fs.String("color", "auto", cliText(preLanguage, "flag_color"))
	lang := fs.String("lang", "auto", cliText(preLanguage, "flag_lang"))
	shell := fs.String("shell", "", cliText(preLanguage, "flag_shell"))
	update := fs.String("update", "", cliText(preLanguage, "flag_update"))
	if err := fs.Parse(args); err != nil {
		return cliFlagParseError(preLanguage, err)
	}
	if *help {
		if _, err := fmt.Fprint(out, cliTextFormat(preLanguage, "help_usage", map[string]string{"binary": filepath.Base(os.Args[0])})); err != nil {
			return err
		}
		if err := printCLIFlagDefaults(out, fs); err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, cliText(preLanguage, "help_commands")); err != nil {
			return err
		}
		return nil
	}
	if *showVersion {
		_, err := fmt.Fprint(out, cliTextFormat(preLanguage, "version_line", map[string]string{"binary": filepath.Base(os.Args[0]), "version": Version, "commit": CommitID, "date": clientBuildDate(preLanguage)}))
		return err
	}
	if *shell != "" {
		return printClientShell(out, *shell, fs.Args(), preLanguage)
	}
	if *update != "" && *update != "check" && *update != "yes" {
		return cliError(preLanguage, "update_option", nil)
	}
	settings, err := loadCLIConfigFile(*configName, preLanguage)
	if err != nil {
		return err
	}
	*lang = resolveCLILanguage(*lang, settings.Lang)
	token, err := resolveCLIToken(*settings, *tokenFlag, *tokenFileFlag, *lang)
	if err != nil {
		return err
	}
	logFile, err := initClientLog(settings, *lang)
	if err != nil {
		return err
	}
	defer func() {
		if runErr != nil {
			log.New(logFile, "", log.LstdFlags|log.LUTC).Print("command failed")
		} else if settings.Logging.Level == "debug" || settings.Logging.Level == "info" {
			log.New(logFile, "", log.LstdFlags|log.LUTC).Print("command completed")
		}
		if closeErr := logFile.Close(); runErr == nil && closeErr != nil {
			runErr = cliError(*lang, "operation_failed", map[string]string{"operation": "close CLI log", "error": closeErr.Error()})
		}
	}()
	flagSet := make(map[string]bool)
	fs.Visit(func(item *flag.Flag) { flagSet[item.Name] = true })
	if !flagSet["output"] && !flagSet["format"] {
		*output = os.Getenv("ANIME_OUTPUT_FORMAT")
		if *output == "" {
			*output = settings.Output.Format
		}
	}
	if *output == "" {
		*output = "table"
	}
	if !flagSet["color"] {
		*color = os.Getenv("ANIME_COLOR")
		if *color == "" {
			*color = settings.Output.Color
		}
	}
	if *color == "" {
		*color = "auto"
	}
	if value := os.Getenv("ANIME_SERVER_API_VERSION"); value != "" {
		settings.Server.APIVersion = value
	}
	if value := os.Getenv("ANIME_SERVER_TIMEOUT"); value != "" {
		settings.Server.Timeout = value
	}
	if value := os.Getenv("ANIME_SERVER_RETRY"); value != "" {
		retry, err := strconv.Atoi(value)
		if err != nil {
			return cliError(*lang, "env_integer", map[string]string{"name": "ANIME_SERVER_RETRY"})
		}
		settings.Server.Retry = retry
	}
	if value := os.Getenv("ANIME_SERVER_RETRY_DELAY"); value != "" {
		settings.Server.RetryDelay = value
	}
	if value := os.Getenv("ANIME_DEBUG"); value != "" {
		settings.Debug = value == "true" || value == "1"
	}
	if *output != "table" && *output != "json" && *output != "yaml" && *output != "plain" && *output != "csv" {
		return cliError(*lang, "output_option", nil)
	}
	if *color != "auto" && *color != "yes" && *color != "no" {
		return cliError(*lang, "color_option", nil)
	}
	serverFlagSet := flagSet["server"] && *serverURL != ""
	serverEnv := strings.TrimSpace(os.Getenv("ANIME_SERVER_PRIMARY"))
	domainEnv := strings.TrimSpace(os.Getenv("DOMAIN"))
	configServer := strings.TrimSpace(settings.Server.Primary)
	resolvedURL := ""
	configServerValid := false
	wizardUsed := false
	triedURLs := make([]string, 0, 2)
	if serverFlagSet {
		resolvedURL = *serverURL
		if err := testServerConnection(resolvedURL, *lang); err != nil {
			return serverResolutionError(resolvedURL, err)
		}
	} else if serverEnv != "" {
		resolvedURL = serverEnv
		if err := testServerConnection(resolvedURL, *lang); err != nil {
			return serverResolutionError(resolvedURL, err)
		}
	} else if domainEnv != "" {
		resolvedURL = domainServerURL(domainEnv, os.Getenv("PORT"))
		if err := testServerConnection(resolvedURL, *lang); err != nil {
			return serverResolutionError(resolvedURL, err)
		}
	} else if configServer != "" {
		triedURLs = append(triedURLs, safeServerAddress(configServer))
		if err := testServerConnection(configServer, *lang); err == nil {
			resolvedURL, configServerValid = configServer, true
		}
	}
	if resolvedURL == "" && strings.TrimSpace(OfficialSite) != "" {
		officialSite := strings.TrimSpace(OfficialSite)
		triedURLs = append(triedURLs, safeServerAddress(officialSite))
		if err := testServerConnection(officialSite, *lang); err == nil {
			resolvedURL = officialSite
		}
	}
	if resolvedURL == "" {
		if isTerminal() {
			configuredURL, promptErr := promptForServerURL(os.Stdin, out, *lang)
			if promptErr != nil {
				return promptErr
			}
			resolvedURL = configuredURL
			wizardUsed = true
		} else {
			requiredErr := cliError(*lang, "server_required", nil)
			if len(triedURLs) > 0 {
				return fmt.Errorf("%s: %w", strings.Join(triedURLs, ", "), requiredErr)
			}
			return requiredErr
		}
	}
	*serverURL = resolvedURL
	base, err := url.Parse(*serverURL)
	if err != nil || (base.Scheme != "https" && base.Scheme != "http") || base.Host == "" || base.User != nil || base.Fragment != "" {
		return cliError(*lang, "server_url", nil)
	}
	if (serverFlagSet || wizardUsed) && !configServerValid && (configServer == "" || testServerConnection(configServer, *lang) != nil) {
		settings.Server.Primary = *serverURL
		if err := saveCLIConfigAt(settings, *configName, *lang); err != nil {
			return err
		}
	}
	if *update != "" || fs.NArg() == 0 || *serverURL != "" {
		updateAction, updateErr := checkCLIUpdate(*serverURL, settings.Server.Timeout, *lang)
		if updateErr != nil {
			if cliErrorKey(updateErr) == "update_too_old" {
				required := cliErrorValue(updateErr, "version")
				log.New(logFile, "", log.LstdFlags|log.LUTC).Printf("event=cli.update_forced current_version=%q required_version=%q", Version, required)
				return updateErr
			}
			if *update != "" {
				return updateErr
			}
			if _, writeErr := fmt.Fprintln(errOut, cliTextFormat(*lang, "update_check_unavailable", map[string]string{"error": updateErr.Error()})); writeErr != nil {
				return writeErr
			}
		} else if updateAction != nil {
			if *update == "check" {
				_, err := fmt.Fprintln(out, cliTextFormat(*lang, "update_available", map[string]string{"version": updateAction.Version, "current": Version}))
				return err
			}
			install := false
			if isTerminal() {
				install, err = confirmCLIUpdate(out, updateAction.Version, *lang)
				if err != nil {
					return err
				}
			} else if *update == "yes" && settings.Update.Auto {
				install = true
			}
			if *update == "yes" && !isTerminal() && !settings.Update.Auto {
				return cliError(*lang, "update_auto_required", nil)
			}
			if install {
				if err := installCLIUpdate(*serverURL, settings.Server.Timeout, *lang, token, *updateAction); err != nil {
					if cliErrorKey(err) == "update_checksum_invalid" {
						log.New(logFile, "", log.LstdFlags|log.LUTC).Printf("event=cli.update_checksum_invalid version=%q platform=%q", updateAction.Version, runtime.GOOS+"-"+runtime.GOARCH)
					}
					return err
				}
				log.New(logFile, "", log.LstdFlags|log.LUTC).Printf("event=cli.update_completed old_version=%q new_version=%q platform=%q", Version, updateAction.Version, runtime.GOOS+"-"+runtime.GOARCH)
				if _, err := fmt.Fprintln(errOut, cliTextFormat(*lang, "update_completed", map[string]string{"old_version": Version, "new_version": updateAction.Version, "platform": runtime.GOOS + "-" + runtime.GOARCH})); err != nil {
					return err
				}
				if _, err := fmt.Fprintln(errOut, cliTextFormat(*lang, "restarting", map[string]string{"version": updateAction.Version})); err != nil {
					return err
				}
				return updater.RestartSelf(stripCLIUpdateYes(os.Args[1:]))
			}
			if updateAction.Forced {
				log.New(logFile, "", log.LstdFlags|log.LUTC).Printf("event=cli.update_forced current_version=%q required_version=%q", Version, updateAction.Minimum)
				return forcedCLIUpdateError(updateAction.Minimum, *lang)
			}
		} else if *update == "check" {
			_, err := fmt.Fprintln(out, cliTextFormat(*lang, "up_to_date", map[string]string{"version": Version}))
			return err
		} else if *update == "yes" && fs.NArg() == 0 {
			_, err := fmt.Fprintln(out, cliTextFormat(*lang, "up_to_date", map[string]string{"version": Version}))
			return err
		}
	}
	if fs.NArg() == 0 && isTerminal() && settings.TUI.Enabled {
		return runTUI(*serverURL, settings.Server.APIVersion, settings.Server.Timeout, *lang, settings.TUI.Theme, settings.TUI.Mouse, settings.TUI.Unicode, token)
	}
	if fs.NArg() == 0 {
		return cliError(*lang, "command_required", nil)
	}
	if !validAPIVersion(settings.Server.APIVersion) {
		return cliError(*lang, "api_version", nil)
	}
	endpoint := "/api/" + settings.Server.APIVersion + "/random"
	query := url.Values{}
	statusCommand := fs.Arg(0) == "status"
	switch fs.Arg(0) {
	case "random":
	case "status":
		endpoint = "/api/" + settings.Server.APIVersion + "/server/healthz"
	case "list":
		endpoint = "/api/" + settings.Server.APIVersion + "/quotes"
	case "search":
		if fs.NArg() < 2 {
			return cliError(*lang, "search_query_required", nil)
		}
		endpoint = "/api/" + settings.Server.APIVersion + "/quotes"
		query.Set("q", strings.Join(fs.Args()[1:], " "))
	default:
		return cliError(*lang, "unknown_command", map[string]string{"command": fs.Arg(0)})
	}
	base.Path = strings.TrimRight(base.Path, "/") + endpoint
	base.RawQuery = query.Encode()
	timeout, err := time.ParseDuration(settings.Server.Timeout)
	if err != nil || timeout <= 0 {
		return cliError(*lang, "positive_duration", map[string]string{"field": "server.timeout"})
	}
	if settings.Server.Retry < 0 {
		return cliError(*lang, "nonnegative_value", map[string]string{"field": "server.retry"})
	}
	retryDelay, err := time.ParseDuration(settings.Server.RetryDelay)
	if err != nil || retryDelay < 0 {
		return cliError(*lang, "nonnegative_duration", map[string]string{"field": "server.retry_delay"})
	}
	requestURL := base.String()
	cacheDir := cliCacheDirectory()
	cacheTTL, err := time.ParseDuration(settings.Cache.TTL)
	if err != nil || cacheTTL < 0 {
		return cliError(*lang, "nonnegative_duration", map[string]string{"field": "cache.ttl"})
	}
	cacheLimit, err := parseByteSize(settings.Cache.MaxSize, *lang)
	if err != nil {
		return cliError(*lang, "invalid_size", map[string]string{"field": "cache.max_size", "error": err.Error()})
	}
	var body []byte
	if settings.Cache.Enabled && fs.Arg(0) != "random" && !statusCommand {
		body, err = readCachedResponse(cacheDir, requestURL, cacheTTL, *lang)
		if err != nil {
			return err
		}
	}
	if body == nil {
		if !settings.Output.Quiet && (*debug || settings.Debug || settings.Output.Verbose || os.Getenv("ANIME_DEBUG") == "true") {
			if _, err := fmt.Fprintln(errOut, cliTextFormat(*lang, "debug_request", map[string]string{"method": "GET", "url": requestURL})); err != nil {
				return err
			}
		}
		body, err = fetchResponse(requestURL, timeout, settings.Server.Retry, retryDelay, *lang, token)
		if err != nil {
			if cliErrorKey(err) == "http_status" {
				return err
			}
			return cliError(*lang, "request_failed", map[string]string{"error": err.Error()})
		}
		if settings.Cache.Enabled && fs.Arg(0) != "random" && !statusCommand {
			if err := storeCachedResponse(cacheDir, requestURL, body, cacheLimit, *lang); err != nil {
				return err
			}
		}
	}
	if *output == "json" {
		_, err = fmt.Fprintln(out, strings.TrimSpace(string(body)))
		return err
	}
	var value interface{}
	if err := json.Unmarshal(body, &value); err != nil {
		return cliError(*lang, "invalid_json", map[string]string{"error": err.Error()})
	}
	useColor := false
	switch *color {
	case "yes":
		useColor = true
	case "auto":
		useColor = commonoutput.ColorEnabled(nil)
	}
	if statusCommand {
		return renderStatus(out, value, *output, useColor, *lang)
	}
	return renderFormat(out, value, *output, useColor, *lang)
}

func renderStatus(out io.Writer, value interface{}, format string, useColor bool, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	statusResponse, ok := value.(map[string]interface{})
	if !ok {
		return cliError(language, "unexpected_response", nil)
	}
	status, ok := statusResponse["status"].(string)
	if !ok || strings.TrimSpace(status) == "" {
		return cliError(language, "unexpected_response", nil)
	}
	switch format {
	case "json":
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(statusResponse)
	case "yaml":
		return yaml.NewEncoder(out).Encode(statusResponse)
	case "csv":
		writer := csv.NewWriter(out)
		if err := writer.Write([]string{"status"}); err != nil {
			return err
		}
		if err := writer.Write([]string{status}); err != nil {
			return err
		}
		writer.Flush()
		return writer.Error()
	case "plain":
		_, err := fmt.Fprintln(out, status)
		return err
	case "table":
		message := cliTextFormat(language, "status_summary", map[string]string{"status": status})
		if useColor {
			message = "\033[1m" + message + "\033[0m"
		}
		_, err := fmt.Fprintln(out, message)
		return err
	default:
		return cliError(language, "unsupported_output", map[string]string{"format": format})
	}
}

func printCLIFlagDefaults(out io.Writer, flags *flag.FlagSet) error {
	valueNames := map[string]string{
		"server": "URL", "token": "TOKEN", "token-file": "FILE", "config": "NAME",
		"output": "FORMAT", "format": "FORMAT", "color": "{auto|yes|no}", "lang": "CODE",
		"shell": "COMMAND", "update": "check|yes",
	}
	var writeErr error
	flags.VisitAll(func(item *flag.Flag) {
		if writeErr != nil {
			return
		}
		label := "--" + item.Name
		switch item.Name {
		case "help", "version":
			return
		case "h":
			label = "-h, --help"
		case "v":
			label = "-v, --version"
		}
		if valueName := valueNames[item.Name]; valueName != "" {
			label += " " + valueName
		}
		_, writeErr = fmt.Fprintf(out, "%-38s - %s\n", label, item.Usage)
	})
	return writeErr
}

func render(out io.Writer, value interface{}, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	writeQuote := func(item map[string]interface{}) error {
		_, err := fmt.Fprint(out, cliTextFormat(language, "quote_labels", map[string]string{"quote": fmt.Sprint(item["quote"]), "character": fmt.Sprint(item["character"]), "anime": fmt.Sprint(item["anime"])}))
		return err
	}
	if envelope, ok := value.(map[string]interface{}); ok {
		if data, exists := envelope["data"]; exists {
			value = data
		}
	}
	switch v := value.(type) {
	case map[string]interface{}:
		return writeQuote(v)
	case []interface{}:
		for _, item := range v {
			if quote, ok := item.(map[string]interface{}); ok {
				if err := writeQuote(quote); err != nil {
					return err
				}
			}
		}
	default:
		return cliError(language, "unexpected_response", nil)
	}
	return nil
}

func renderFormat(out io.Writer, value interface{}, format string, useColor bool, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	if envelope, ok := value.(map[string]interface{}); ok {
		if data, exists := envelope["data"]; exists {
			value = data
		}
	}
	if format == "json" {
		encoder := json.NewEncoder(out)
		encoder.SetIndent("", "  ")
		return encoder.Encode(value)
	}
	quotes, err := responseQuotes(value, language)
	if err != nil {
		return cliError(language, "unexpected_response", map[string]string{"error": err.Error()})
	}
	switch format {
	case "plain":
		for _, quote := range quotes {
			if _, err := fmt.Fprintln(out, quote.Quote); err != nil {
				return err
			}
		}
		return nil
	case "csv":
		writer := csv.NewWriter(out)
		if err := writer.Write([]string{cliText(language, "table_anime"), cliText(language, "table_character"), cliText(language, "table_quote")}); err != nil {
			return err
		}
		for _, quote := range quotes {
			if err := writer.Write([]string{quote.Anime, quote.Character, quote.Quote}); err != nil {
				return err
			}
		}
		writer.Flush()
		return writer.Error()
	case "yaml":
		return yaml.NewEncoder(out).Encode(value)
	case "table":
		header := strings.Join([]string{strings.ToUpper(cliText(language, "table_anime")), strings.ToUpper(cliText(language, "table_character")), strings.ToUpper(cliText(language, "table_quote"))}, "\t")
		if useColor {
			header = "\033[1m" + header + "\033[0m"
		}
		if _, err := fmt.Fprintln(out, header); err != nil {
			return err
		}
		for _, quote := range quotes {
			if _, err := fmt.Fprintf(out, "%s\t%s\t%s\n", quote.Anime, quote.Character, quote.Quote); err != nil {
				return err
			}
		}
		return nil
	default:
		return cliError(language, "unsupported_output", map[string]string{"format": format})
	}
}

func fetchResponse(requestURL string, timeout time.Duration, retries int, retryDelay time.Duration, lang, token string) ([]byte, error) {
	client := &http.Client{Timeout: timeout}
	token = strings.TrimSpace(token)
	var lastErr error
	for attempt := 0; attempt <= retries; attempt++ {
		request, err := http.NewRequest(http.MethodGet, requestURL, nil)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Accept", "application/json")
		request.Header.Set("Accept-Language", lang)
		request.Header.Set("User-Agent", projectName+"-cli/"+Version)
		if token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
		response, err := client.Do(request)
		if err != nil {
			lastErr = err
		} else {
			body, readErr := io.ReadAll(io.LimitReader(response.Body, 8<<20))
			closeErr := response.Body.Close()
			if readErr != nil {
				lastErr = readErr
			} else if closeErr != nil {
				lastErr = closeErr
			} else if response.StatusCode >= 200 && response.StatusCode < 300 {
				return body, nil
			} else {
				lastErr = cliError(lang, "http_status", map[string]string{"status": strconv.Itoa(response.StatusCode)})
				if response.StatusCode < 500 || response.StatusCode > 599 {
					return nil, lastErr
				}
			}
		}
		if attempt < retries && retryDelay > 0 {
			time.Sleep(retryDelay)
		}
	}
	return nil, lastErr
}

func resolveCLIToken(settings cliSettings, tokenFlag, tokenFileFlag, lang string) (string, error) {
	if tokenFlag != "" {
		return strings.TrimSpace(tokenFlag), nil
	}
	tokenFile := tokenFileFlag
	if tokenFile == "" {
		tokenFile = settings.Auth.TokenFile
	}
	if tokenFile != "" {
		data, err := os.ReadFile(tokenFile)
		if err != nil {
			return "", cliError(lang, "operation_failed", map[string]string{"operation": "read auth.token_file", "error": err.Error()})
		}
		return strings.TrimSpace(string(data)), nil
	}
	return strings.TrimSpace(settings.Auth.Token), nil
}

func validAPIVersion(version string) bool {
	if len(version) < 2 || version[0] != 'v' {
		return false
	}
	for _, digit := range version[1:] {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

func cliCacheDirectory() string {
	_, dirs, err := cliDirectories()
	if err != nil || len(dirs) < 3 {
		return ""
	}
	return dirs[2]
}

func cachePath(cacheDir, requestURL string) string {
	hash := sha256.Sum256([]byte(requestURL))
	return filepath.Join(cacheDir, hex.EncodeToString(hash[:])+".cache")
}

func readCachedResponse(cacheDir, requestURL string, ttl time.Duration, languages ...string) ([]byte, error) {
	language := cliLanguageOrDefault(languages)
	if cacheDir == "" || ttl == 0 {
		return nil, nil
	}
	path := cachePath(cacheDir, requestURL)
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, cliError(language, "operation_failed", map[string]string{"operation": "inspect cached response", "error": err.Error()})
	}
	if time.Since(info.ModTime()) > ttl {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, cliError(language, "operation_failed", map[string]string{"operation": "remove expired cached response", "error": err.Error()})
		}
		return nil, nil
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, cliError(language, "operation_failed", map[string]string{"operation": "read cached response", "error": err.Error()})
	}
	return body, nil
}

func storeCachedResponse(cacheDir, requestURL string, body []byte, maxSize int64, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	if cacheDir == "" || maxSize == 0 || int64(len(body)) > maxSize {
		return nil
	}
	entries, err := os.ReadDir(cacheDir)
	if err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "list response cache", "error": err.Error()})
	}
	type cacheEntry struct {
		path string
		size int64
		mod  time.Time
	}
	var cached []cacheEntry
	var total int64
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".cache" {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return cliError(language, "operation_failed", map[string]string{"operation": "inspect response cache", "error": err.Error()})
		}
		cached = append(cached, cacheEntry{path: filepath.Join(cacheDir, entry.Name()), size: info.Size(), mod: info.ModTime()})
		total += info.Size()
	}
	path := cachePath(cacheDir, requestURL)
	var previousSize int64
	for _, item := range cached {
		if item.path == path {
			previousSize = item.size
		}
	}
	needed := total - previousSize + int64(len(body)) - maxSize
	if needed > 0 {
		sort.Slice(cached, func(i, j int) bool { return cached[i].mod.Before(cached[j].mod) })
		for _, item := range cached {
			if item.path == path {
				continue
			}
			if err := os.Remove(item.path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return cliError(language, "operation_failed", map[string]string{"operation": "evict response cache", "error": err.Error()})
			}
			needed -= item.size
			if needed <= 0 {
				break
			}
		}
	}
	if err := os.WriteFile(path, body, 0600); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "write response cache", "error": err.Error()})
	}
	return nil
}

func parseByteSize(value string, languages ...string) (int64, error) {
	language := cliLanguageOrDefault(languages)
	value = strings.TrimSpace(strings.ToUpper(value))
	if value == "" {
		return 0, cliError(language, "size_empty", nil)
	}
	multiplier := int64(1)
	switch {
	case strings.HasSuffix(value, "KB"):
		multiplier = 1 << 10
		value = strings.TrimSpace(strings.TrimSuffix(value, "KB"))
	case strings.HasSuffix(value, "MB"):
		multiplier = 1 << 20
		value = strings.TrimSpace(strings.TrimSuffix(value, "MB"))
	case strings.HasSuffix(value, "GB"):
		multiplier = 1 << 30
		value = strings.TrimSpace(strings.TrimSuffix(value, "GB"))
	case strings.HasSuffix(value, "B"):
		value = strings.TrimSpace(strings.TrimSuffix(value, "B"))
	}
	amount, err := strconv.ParseInt(value, 10, 64)
	if err != nil || amount < 0 || amount > int64(^uint64(0)>>1)/multiplier {
		return 0, cliError(language, "size_invalid", nil)
	}
	return amount * multiplier, nil
}

func responseQuotes(value interface{}, languages ...string) ([]quoteRecord, error) {
	language := cliLanguageOrDefault(languages)
	decode := func(value interface{}) (quoteRecord, error) {
		encoded, err := json.Marshal(value)
		if err != nil {
			return quoteRecord{}, err
		}
		var quote quoteRecord
		if err := json.Unmarshal(encoded, &quote); err != nil {
			return quoteRecord{}, err
		}
		return quote, nil
	}
	switch items := value.(type) {
	case map[string]interface{}:
		quote, err := decode(items)
		return []quoteRecord{quote}, err
	case []interface{}:
		quotes := make([]quoteRecord, 0, len(items))
		for _, item := range items {
			quote, err := decode(item)
			if err != nil {
				return nil, err
			}
			quotes = append(quotes, quote)
		}
		return quotes, nil
	default:
		return nil, cliError(language, "unexpected_response", nil)
	}
}

type cliSettings struct {
	Lang   string `yaml:"lang"`
	Server struct {
		Primary    string `yaml:"primary"`
		APIVersion string `yaml:"api_version"`
		Timeout    string `yaml:"timeout"`
		Retry      int    `yaml:"retry"`
		RetryDelay string `yaml:"retry_delay"`
	} `yaml:"server"`
	Auth struct {
		Token     string `yaml:"token"`
		TokenFile string `yaml:"token_file"`
	} `yaml:"auth"`
	Output struct {
		Format  string `yaml:"format"`
		Color   string `yaml:"color"`
		Pager   string `yaml:"pager"`
		Quiet   bool   `yaml:"quiet"`
		Verbose bool   `yaml:"verbose"`
	} `yaml:"output"`
	TUI struct {
		Enabled bool   `yaml:"enabled"`
		Theme   string `yaml:"theme"`
		Mouse   bool   `yaml:"mouse"`
		Unicode bool   `yaml:"unicode"`
	} `yaml:"tui"`
	Logging struct {
		Level    string `yaml:"level"`
		File     string `yaml:"file"`
		MaxSize  string `yaml:"max_size"`
		MaxFiles int    `yaml:"max_files"`
	} `yaml:"logging"`
	Cache struct {
		Enabled bool   `yaml:"enabled"`
		TTL     string `yaml:"ttl"`
		MaxSize string `yaml:"max_size"`
	} `yaml:"cache"`
	Update struct {
		Auto          bool   `yaml:"auto"`
		CheckInterval string `yaml:"check_interval"`
		Channel       string `yaml:"channel"`
	} `yaml:"update"`
	Debug bool `yaml:"debug"`
}

func cliDirectories(languages ...string) (string, []string, error) {
	language := cliLanguageOrDefault(languages)
	base, err := os.UserConfigDir()
	if err != nil {
		return "", nil, cliError(language, "operation_failed", map[string]string{"operation": "resolve user configuration directory", "error": err.Error()})
	}
	if runtime.GOOS != "windows" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", nil, cliError(language, "operation_failed", map[string]string{"operation": "resolve user home directory", "error": err.Error()})
		}
		base = filepath.Join(home, ".config")
	}
	configDir := filepath.Join(base, "apimgr", "anime")
	if runtime.GOOS == "windows" {
		localBase := os.Getenv("LOCALAPPDATA")
		if localBase == "" {
			return "", nil, cliError(language, "environment_missing", map[string]string{"name": "LOCALAPPDATA"})
		}
		return filepath.Join(configDir, "cli.yml"), []string{configDir, filepath.Join(localBase, "apimgr", "anime", "data"), filepath.Join(localBase, "apimgr", "anime", "cache"), filepath.Join(localBase, "apimgr", "anime", "log")}, nil
	}
	dataBase, err := os.UserHomeDir()
	if err != nil {
		return "", nil, cliError(language, "operation_failed", map[string]string{"operation": "resolve user data directory", "error": err.Error()})
	}
	return filepath.Join(configDir, "cli.yml"), []string{configDir, filepath.Join(dataBase, ".local", "share", "apimgr", "anime"), filepath.Join(dataBase, ".cache", "apimgr", "anime"), filepath.Join(dataBase, ".local", "log", "apimgr", "anime")}, nil
}

func loadCLIConfig() (*cliSettings, error) {
	return loadCLIConfigFile("")
}

func loadCLIConfigFile(configName string, languages ...string) (*cliSettings, error) {
	language := cliLanguageOrDefault(languages)
	path, dirs, err := cliDirectories(language)
	if err != nil {
		return nil, err
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, cliError(language, "operation_failed", map[string]string{"operation": "create user directory", "error": err.Error()})
		}
		if err := os.Chmod(dir, 0700); err != nil {
			return nil, cliError(language, "operation_failed", map[string]string{"operation": "secure user directory", "error": err.Error()})
		}
	}
	if configName != "" {
		path, err = resolveCLIConfigPath(path, configName, language)
		if err != nil {
			return nil, err
		}
	}
	settings := defaultCLISettings()
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		if configName != "" {
			return nil, cliError(language, "config_missing", map[string]string{"path": path})
		}
		return settings, saveCLIConfigAt(settings, "", language)
	}
	if err != nil {
		return nil, cliError(language, "operation_failed", map[string]string{"operation": "read cli.yml", "error": err.Error()})
	}
	if err := yaml.Unmarshal(data, settings); err != nil {
		return nil, cliError(language, "config_parse", map[string]string{"error": err.Error()})
	}
	return settings, nil
}

func defaultCLISettings() *cliSettings {
	settings := &cliSettings{}
	settings.Server.APIVersion = "v1"
	settings.Server.Timeout = "30s"
	settings.Server.Retry = 3
	settings.Server.RetryDelay = "1s"
	settings.Output.Format = "table"
	settings.Output.Color = "auto"
	settings.Output.Pager = "auto"
	settings.TUI.Enabled = true
	settings.TUI.Theme = "dark"
	settings.TUI.Mouse = true
	settings.TUI.Unicode = true
	settings.Logging.Level = "warn"
	settings.Logging.MaxSize = "10MB"
	settings.Logging.MaxFiles = 5
	settings.Cache.Enabled = true
	settings.Cache.TTL = "5m"
	settings.Cache.MaxSize = "100MB"
	settings.Update.CheckInterval = "per_invocation"
	settings.Update.Channel = "stable"
	return settings
}

func initClientLog(settings *cliSettings, languages ...string) (*os.File, error) {
	language := cliLanguageOrDefault(languages)
	level := strings.ToLower(settings.Logging.Level)
	if level != "debug" && level != "info" && level != "warn" && level != "error" {
		return nil, cliError(language, "logging_level", nil)
	}
	if settings.Logging.MaxFiles < 0 {
		return nil, cliError(language, "nonnegative_value", map[string]string{"field": "logging.max_files"})
	}
	maxSize, err := parseByteSize(settings.Logging.MaxSize, language)
	if err != nil || maxSize == 0 {
		return nil, cliError(language, "positive_size", map[string]string{"field": "logging.max_size"})
	}
	path := settings.Logging.File
	if path == "" {
		_, dirs, err := cliDirectories(language)
		if err != nil {
			return nil, err
		}
		path = filepath.Join(dirs[3], "cli.log")
	}
	dir := filepath.Dir(path)
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return nil, cliError(language, "operation_failed", map[string]string{"operation": "create CLI log directory", "error": err.Error()})
		}
		if err := os.Chmod(dir, 0700); err != nil {
			return nil, cliError(language, "operation_failed", map[string]string{"operation": "secure CLI log directory", "error": err.Error()})
		}
	} else if err != nil {
		return nil, cliError(language, "operation_failed", map[string]string{"operation": "inspect CLI log directory", "error": err.Error()})
	}
	if info, err := os.Stat(path); err == nil && info.Size() >= maxSize {
		if err := rotateClientLog(path, settings.Logging.MaxFiles, language); err != nil {
			return nil, err
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, cliError(language, "operation_failed", map[string]string{"operation": "inspect CLI log", "error": err.Error()})
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return nil, cliError(language, "operation_failed", map[string]string{"operation": "open CLI log", "error": err.Error()})
	}
	if err := file.Chmod(0600); err != nil {
		_ = file.Close()
		return nil, cliError(language, "operation_failed", map[string]string{"operation": "secure CLI log", "error": err.Error()})
	}
	return file, nil
}

func rotateClientLog(logPath string, maxFiles int, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	if maxFiles == 0 {
		if err := os.Truncate(logPath, 0); err != nil {
			return cliError(language, "operation_failed", map[string]string{"operation": "truncate CLI log", "error": err.Error()})
		}
		return nil
	}
	if err := os.Remove(logPath + "." + strconv.Itoa(maxFiles)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return cliError(language, "operation_failed", map[string]string{"operation": "remove old CLI log", "error": err.Error()})
	}
	for index := maxFiles - 1; index >= 1; index-- {
		oldPath := logPath + "." + strconv.Itoa(index)
		newPath := logPath + "." + strconv.Itoa(index+1)
		if err := os.Rename(oldPath, newPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return cliError(language, "operation_failed", map[string]string{"operation": "rotate CLI log", "error": err.Error()})
		}
	}
	if err := os.Rename(logPath, logPath+".1"); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "rotate CLI log", "error": err.Error()})
	}
	return nil
}

func resolveCLIConfigPath(defaultPath, name string, languages ...string) (string, error) {
	language := cliLanguageOrDefault(languages)
	if strings.HasPrefix(name, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", cliError(language, "operation_failed", map[string]string{"operation": "resolve user home directory", "error": err.Error()})
		}
		name = filepath.Join(home, name[2:])
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(filepath.Dir(defaultPath), name)
	}
	if ext := filepath.Ext(name); ext == ".yml" || ext == ".yaml" {
		return name, nil
	}
	if filepath.Ext(name) != "" {
		return "", cliError(language, "config_extension", nil)
	}
	if _, err := os.Stat(name + ".yml"); err == nil {
		return name + ".yml", nil
	}
	if _, err := os.Stat(name + ".yaml"); err == nil {
		return name + ".yaml", nil
	}
	return name + ".yml", nil
}

func saveCLIConfig(settings *cliSettings) error {
	return saveCLIConfigAt(settings, "")
}

func saveCLIConfigAt(settings *cliSettings, configName string, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	path, _, err := cliDirectories(language)
	if err != nil {
		return err
	}
	if configName != "" {
		path, err = resolveCLIConfigPath(path, configName, language)
		if err != nil {
			return err
		}
	}
	data, err := yaml.Marshal(settings)
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "write cli.yml", "error": err.Error()})
	}
	if err := os.Chmod(path, 0600); err != nil {
		return cliError(language, "operation_failed", map[string]string{"operation": "secure cli.yml", "error": err.Error()})
	}
	return nil
}

func isTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd()))
}

func clientBuildDate(languages ...string) string {
	seconds, err := strconv.ParseInt(BuildEpoch, 10, 64)
	if err != nil || seconds <= 0 {
		return cliText(cliLanguageOrDefault(languages), "not_available")
	}
	return time.Unix(seconds, 0).UTC().Format(time.RFC3339)
}

func printClientShell(out io.Writer, command string, args []string, languages ...string) error {
	language := cliLanguageOrDefault(languages)
	shell := ""
	if len(args) > 0 {
		shell = args[0]
	} else {
		shell = filepath.Base(os.Getenv("SHELL"))
	}
	if shell == "" {
		shell = "bash"
	}
	name := filepath.Base(os.Args[0])
	if command == "init" {
		switch shell {
		case "bash", "zsh":
			_, err := fmt.Fprintf(out, "source <(%s --shell completions %s)\n", name, shell)
			return err
		case "fish":
			_, err := fmt.Fprintf(out, "%s --shell completions fish | source\n", name)
			return err
		case "sh", "dash", "ksh":
			_, err := fmt.Fprintf(out, "eval \"$(%s --shell completions %s)\"\n", name, shell)
			return err
		case "powershell", "pwsh":
			_, err := fmt.Fprintf(out, "Invoke-Expression (& %s --shell completions powershell)\n", name)
			return err
		default:
			return cliError(language, "unsupported_shell", map[string]string{"shell": shell})
		}
	}
	if command != "completions" {
		return cliError(language, "shell_operation", nil)
	}
	commands := "random list search status"
	flags := "--server --token --token-file --config --output --format --color --lang --shell --debug --help --version"
	serverDescription := shellSingleQuote(cliText(language, "flag_server"))
	tokenDescription := shellSingleQuote(cliText(language, "flag_token"))
	tokenFileDescription := shellSingleQuote(cliText(language, "flag_token_file"))
	configDescription := shellSingleQuote(cliText(language, "flag_config"))
	outputDescription := shellSingleQuote(cliText(language, "flag_output"))
	formatDescription := shellSingleQuote(cliText(language, "flag_format"))
	colorDescription := shellSingleQuote(cliText(language, "flag_color"))
	langDescription := shellSingleQuote(cliText(language, "flag_lang"))
	shellDescription := shellSingleQuote(cliText(language, "flag_shell"))
	debugDescription := shellSingleQuote(cliText(language, "flag_debug"))
	helpDescription := shellSingleQuote(cliText(language, "flag_help"))
	versionDescription := shellSingleQuote(cliText(language, "flag_version"))
	write := func(format string, args ...interface{}) error {
		_, err := fmt.Fprintf(out, format, args...)
		return err
	}
	switch shell {
	case "bash":
		return write("_%s_complete() {\n  local cur prev\n  cur=\"${COMP_WORDS[COMP_CWORD]}\"\n  prev=\"${COMP_WORDS[COMP_CWORD-1]}\"\n  case \"$prev\" in --server|--token|--token-file|--config|--output|--format|--color|--lang|--shell) return ;; esac\n  COMPREPLY=( $(compgen -W '%s %s' -- \"$cur\") )\n}\ncomplete -F _%s_complete %s\n", completionFunctionName(name), commands, flags, completionFunctionName(name), name)
	case "zsh":
		return write("#compdef %s\n_arguments '1:command:(%s)' '--server[%s]:URL:' '--token[%s]:TOKEN:' '--token-file[%s]:file:_files' '--config[%s]:file:_files' '--output[%s]:(table json yaml plain csv)' '--format[%s]:(table json yaml plain csv)' '--color[%s]:(auto yes no)' '--lang[%s]:' '--shell[%s]:(completions init)' '--debug[%s]' '--help[%s]' '--version[%s]'\n", name, commands, serverDescription, tokenDescription, tokenFileDescription, configDescription, outputDescription, formatDescription, colorDescription, langDescription, shellDescription, debugDescription, helpDescription, versionDescription)
	case "fish":
		for _, item := range strings.Fields(commands) {
			if err := write("complete -c %s -f -n '__fish_use_subcommand' -a %s\n", name, item); err != nil {
				return err
			}
		}
		return write("complete -c %s -l server -r -d '%s'\ncomplete -c %s -l token -r -d '%s'\ncomplete -c %s -l token-file -r -F -d '%s'\ncomplete -c %s -l config -r -F -d '%s'\ncomplete -c %s -l output -r -d '%s' -a 'table json yaml plain csv'\ncomplete -c %s -l format -r -d '%s' -a 'table json yaml plain csv'\ncomplete -c %s -l color -r -d '%s' -a 'auto yes no'\ncomplete -c %s -l lang -r -d '%s'\ncomplete -c %s -l shell -r -d '%s' -a 'completions init'\ncomplete -c %s -l debug -d '%s'\ncomplete -c %s -l help -d '%s'\ncomplete -c %s -l version -d '%s'\n", name, serverDescription, name, tokenDescription, name, tokenFileDescription, name, configDescription, name, outputDescription, name, formatDescription, name, colorDescription, name, langDescription, name, shellDescription, name, debugDescription, name, helpDescription, name, versionDescription)
	case "sh", "dash", "ksh":
		return write("_%s_candidates() { printf '%%s\\n' '%s %s'; }\n", completionFunctionName(name), commands, flags)
	case "powershell", "pwsh":
		return write("Register-ArgumentCompleter -Native -CommandName '%s' -ScriptBlock { param($wordToComplete, $commandAst, $cursorPosition) '%s %s'.Split(' ') | Where-Object { $_.StartsWith($wordToComplete) } | ForEach-Object { [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_) } }\n", name, commands, flags)
	default:
		return cliError(language, "unsupported_shell", map[string]string{"shell": shell})
	}
}

func shellSingleQuote(value string) string {
	return strings.ReplaceAll(value, "'", "'\\''")
}

func completionFunctionName(binary string) string {
	var builder strings.Builder
	for _, current := range strings.ToLower(binary) {
		if current >= 'a' && current <= 'z' || current >= '0' && current <= '9' {
			builder.WriteRune(current)
		} else {
			builder.WriteByte('_')
		}
	}
	return builder.String()
}
