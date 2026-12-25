package runtime

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/apimgr/anime/src/common/i18n"
	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/paths"
	"golang.org/x/term"
)

func runTorMaintenance(cfg *config.Config, args []string, configDir, dataDir string, assumeYes bool) int {
	filtered := make([]string, 0, len(args))
	for _, arg := range args {
		if arg == "--yes" || strings.HasPrefix(arg, "--yes=") {
			if arg != "--yes=false" {
				assumeYes = true
			}
			continue
		}
		filtered = append(filtered, arg)
	}
	args = filtered
	if len(args) == 0 {
		return torUsageError("--maintenance tor {status|validate|restart|regenerate|vanity|import-keys}")
	}
	operation := args[0]
	endpoint := ""
	method := http.MethodPost
	var body any
	mutating := true
	switch operation {
	case "status":
		endpoint, method, mutating = "/status", http.MethodGet, false
	case "validate":
		endpoint, mutating = "/validate", false
	case "restart":
		endpoint = "/restart"
	case "regenerate":
		endpoint, body = "/regenerate", map[string]any{"confirm": true}
	case "vanity":
		if len(args) < 2 {
			return torUsageError("--maintenance tor vanity {start|stop|apply}")
		}
		switch args[1] {
		case "start":
			if len(args) < 3 || len(args) > 4 {
				return torUsageError("--maintenance tor vanity start <prefix> [workers]")
			}
			request := map[string]any{"prefix": args[2]}
			if len(args) == 4 {
				workers, err := strconv.Atoi(args[3])
				if err != nil {
					return torUsageError("--maintenance tor vanity start <prefix> [workers]")
				}
				request["workers"] = workers
			}
			endpoint, body = "/vanity/start", request
		case "stop":
			endpoint = "/vanity/stop"
		case "apply":
			if len(args) > 3 {
				return torUsageError("--maintenance tor vanity apply [address]")
			}
			if !confirmTorAction("Apply the vanity address? The current address stops working permanently? ", assumeYes) {
				return 1
			}
			request := map[string]any{"confirm": true}
			if len(args) == 3 {
				request["address"] = args[2]
			}
			endpoint, body = "/vanity/apply", request
		default:
			return torUsageError("--maintenance tor vanity {start|stop|apply}")
		}
	case "import-keys":
		if len(args) != 2 {
			return torUsageError("--maintenance tor import-keys <absolute-path>")
		}
		if !confirmTorAction("Import these Tor keys? The current address stops working permanently? ", assumeYes) {
			return 1
		}
		endpoint, body = "/import-keys", map[string]any{"path": args[1], "confirm": true}
	default:
		return torUsageError("--maintenance tor {status|validate|restart|regenerate|vanity|import-keys}")
	}
	if operation == "regenerate" && !confirmTorAction("Regenerate the onion address? The current address stops working permanently? ", assumeYes) {
		return 1
	}
	token := cfg.Server.Token
	if !isRootUser() {
		fmt.Fprint(os.Stderr, "Operator token: ")
		value, err := term.ReadPassword(int(os.Stdin.Fd()))
		fmt.Fprintln(os.Stderr)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		token = strings.TrimSpace(string(value))
	}
	port := strings.TrimSpace(strings.Split(cfg.Server.Port, ",")[0])
	if port == "" {
		fmt.Fprintln(os.Stderr, torCLIMessage("cli.tor.no_server", "Error: no running server detected — start the server first"))
		return 69
	}
	client := &http.Client{Timeout: 10 * time.Second}
	encoded, err := json.Marshal(body)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	response, err := torControlRequest(client, port, method, endpoint, token, encoded, body != nil)
	if err != nil {
		if operation == "status" || operation == "validate" {
			return torOnDiskFallback(cfg, configDir, dataDir, operation)
		}
		fmt.Fprintln(os.Stderr, torCLIMessage("cli.tor.no_server", "Error: no running server detected — start the server first"))
		return 69
	}
	defer func() { _ = response.Body.Close() }()
	responseBody, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	if response.StatusCode == http.StatusNotFound {
		healthResponded := false
		for _, host := range []string{"127.0.0.1", "[::1]"} {
			health, healthErr := client.Get("http://" + host + ":" + port + "/server/healthz")
			if healthErr == nil {
				_ = health.Body.Close()
				healthResponded = true
				break
			}
		}
		if healthResponded {
			fmt.Fprintln(os.Stderr, torCLIMessage("cli.tor.token_rejected", "Error: the operator token was rejected"))
			return 77
		}
		fmt.Fprintln(os.Stderr, torCLIMessage("cli.tor.no_server", "Error: no running server detected — start the server first"))
		return 69
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var failure struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(responseBody, &failure)
		if failure.Message == "" {
			failure.Message = http.StatusText(response.StatusCode)
		}
		fmt.Fprintln(os.Stderr, failure.Message)
		return 1
	}
	if mutating {
		fmt.Println(strings.TrimSpace(string(responseBody)))
		return 0
	}
	fmt.Println(strings.TrimSpace(string(responseBody)))
	return 0
}

func torUsageError(usage string) int {
	fmt.Fprintln(os.Stderr, torCLIMessage("cli.tor.usage", "Error: invalid Tor maintenance arguments"))
	fmt.Fprintf(os.Stderr, "Usage: %s %s\n", commandName(), usage)
	return 2
}

func torControlRequest(client *http.Client, port, method, endpoint, token string, body []byte, hasJSON bool) (*http.Response, error) {
	var lastErr error
	for _, host := range []string{"127.0.0.1", "[::1]"} {
		var requestBody io.Reader
		if hasJSON {
			requestBody = bytes.NewReader(body)
		}
		request, err := http.NewRequest(method, "http://"+host+":"+port+"/server/tor"+endpoint, requestBody)
		if err != nil {
			return nil, err
		}
		request.Header.Set("Authorization", "Bearer "+token)
		if hasJSON {
			request.Header.Set("Content-Type", "application/json")
		}
		response, err := client.Do(request)
		if err == nil {
			return response, nil
		}
		lastErr = err
	}
	return nil, lastErr
}

func confirmTorAction(prompt string, assumeYes bool) bool {
	if assumeYes {
		return true
	}
	fmt.Fprint(os.Stderr, prompt+"[y/N] ")
	answer, err := bufio.NewReader(os.Stdin).ReadString('\n')
	return err == nil && (strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes"))
}

func isRootUser() bool {
	return paths.IsElevated()
}

func torCLIMessage(key, fallback string) string {
	language := "en"
	if languageFlag != nil && strings.TrimSpace(*languageFlag) != "" {
		language = *languageFlag
	}
	value := i18n.Translate(language, key)
	if value == key {
		return fallback
	}
	return value
}

func torOnDiskFallback(cfg *config.Config, configDir, dataDir, operation string) int {
	if operation == "validate" {
		if err := cfg.Tor.Validate(); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			return 1
		}
		fmt.Println(`{"ok":true,"data":{"valid":true,"errors":[]}}`)
		return 0
	}
	hostname, _ := os.ReadFile(filepath.Join(dataDir, "tor", "site", "hostname"))
	data := map[string]any{"running": false, "bootstrap_percent": 0, "circuit_established": false, "version": "", "vanity": map[string]any{"state": "idle"}}
	if value := strings.TrimSpace(string(hostname)); value != "" {
		data["onion_address"] = value
	}
	encoded, _ := json.Marshal(map[string]any{"ok": true, "data": data})
	fmt.Println(string(encoded))
	return 0
}
