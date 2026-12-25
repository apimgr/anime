package runtime

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/apimgr/anime/src/common/i18n"
	"github.com/apimgr/anime/src/config"
	"github.com/apimgr/anime/src/instance"
	"github.com/apimgr/anime/src/paths"
	"github.com/apimgr/anime/src/service"
)

type serverStatusResponse struct {
	Status   string `json:"status"`
	Mode     string `json:"mode"`
	Uptime   string `json:"uptime"`
	Features struct {
		Tor struct {
			Enabled  bool   `json:"enabled"`
			Running  bool   `json:"running"`
			State    string `json:"state"`
			Status   string `json:"status"`
			Hostname string `json:"hostname"`
		} `json:"tor"`
		I2P struct {
			State    string `json:"state"`
			Provider string `json:"provider"`
			Hostname string `json:"hostname"`
		} `json:"i2p"`
	} `json:"features"`
}

func printServerStatus(port, pidFile string, pidEnabled bool, dataDir string, cfg *config.Config) int {
	status, healthCode, err := queryServerStatus(port)
	if err != nil {
		fmt.Println(statusMessage("server", map[string]string{"state": statusMessage("stopped", nil)}))
		fmt.Println(statusMessage("port", map[string]string{"port": port}))
		fmt.Println(statusMessage("tor_unknown", nil))
		printUpdateStatus(cfg, dataDir)
		printStatusProcess(pidFile, pidEnabled)
		fmt.Fprintf(os.Stderr, "Health check failed: %v\n", err)
		return 1
	}
	healthy := healthCode == http.StatusOK && strings.EqualFold(status.Status, "healthy")
	if !healthy {
		fmt.Fprintln(os.Stderr, statusMessage("health_unhealthy", nil))
	}
	serverState := statusMessage("running", nil)
	if strings.EqualFold(status.Status, "starting") {
		serverState = statusMessage("starting", nil)
	}
	fmt.Println(statusMessage("server", map[string]string{"state": serverState}))
	fmt.Println(statusMessage("port", map[string]string{"port": port}))
	fmt.Println(statusMessage("mode", map[string]string{"mode": status.Mode}))
	fmt.Println(statusMessage("uptime", map[string]string{"uptime": status.Uptime}))
	if status.Features.Tor.Enabled && !strings.EqualFold(status.Features.Tor.State, "disabled") && !strings.EqualFold(status.Features.Tor.Status, "disabled") {
		torState := statusMessage("tor_disconnected", nil)
		if status.Features.Tor.Running && strings.EqualFold(status.Features.Tor.Status, "healthy") {
			torState = statusMessage("tor_connected", nil)
		}
		fmt.Printf("\n%s\n", torState)
		if status.Features.Tor.Hostname != "" {
			fmt.Println(statusMessage("tor_address", map[string]string{"address": status.Features.Tor.Hostname}))
		}
	} else {
		fmt.Printf("\n%s\n", statusMessage("tor_disabled", nil))
	}
	i2pState := status.Features.I2P.State
	if i2pState == "" {
		i2pState = "disabled"
	}
	i2pValues := map[string]string{"state": i2pState}
	if i2pState == "running" {
		i2pValues["state"] += " (" + status.Features.I2P.Provider + ")"
	}
	fmt.Printf("\n%s\n", statusMessage("i2p_state", i2pValues))
	i2pAddress := status.Features.I2P.Hostname
	if dataDir != "" {
		if hostname, readErr := os.ReadFile(filepath.Join(dataDir, "i2p", "site", "hostname")); readErr == nil {
			i2pAddress = strings.TrimSpace(string(hostname))
		}
	}
	if i2pState == "running" && i2pAddress != "" {
		fmt.Println(statusMessage("tor_address", map[string]string{"address": i2pAddress}))
	}
	printUpdateStatus(cfg, dataDir)
	printStatusProcess(pidFile, pidEnabled)
	if healthy {
		return 0
	}
	return 1
}

func printUpdateStatus(cfg *config.Config, dataDir string) {
	update := readPersistedUpdateStatus(cfg, dataDir, Version)
	if update.State == "unknown" && update.HasCheck {
		fmt.Println(statusMessage("update_unknown_checked", map[string]string{"checked": update.CheckedAt.Format(time.RFC3339)}))
	} else {
		values := map[string]string{"state": statusMessage("update_"+update.State, nil)}
		key := "update_state"
		if update.Channel != "" {
			values["channel"] = update.Channel
			key = "update_state_channel"
		}
		fmt.Println(statusMessage(key, values))
	}
	if update.TaskFailed {
		fmt.Println(statusMessage("update_task_failed", nil))
	}
}

func statusMessage(key string, values map[string]string) string {
	language := "en"
	if languageFlag != nil && strings.TrimSpace(*languageFlag) != "" {
		language = *languageFlag
	}
	return i18n.TranslateFormat(language, "cli.status."+key, values)
}

func printStatusProcess(pidFile string, pidEnabled bool) {
	if runtime.GOOS == "windows" {
		running, err := service.IsRunning()
		if err != nil {
			fmt.Println(statusMessage("service_unknown", map[string]string{"class": fmt.Sprintf("%T", err)}))
		} else if running {
			fmt.Println(statusMessage("service_running", nil))
		} else {
			fmt.Println(statusMessage("service_stopped", nil))
		}
	} else if pidEnabled && !paths.IsRunningInContainer() && pidFile != "" {
		running, pid, err := instance.CheckPIDFile(pidFile, executableName())
		if err != nil {
			fmt.Println(statusMessage("process_unknown", nil))
		} else if running {
			fmt.Println(statusMessage("process_running", map[string]string{"pid": fmt.Sprint(pid)}))
		} else {
			fmt.Println(statusMessage("process_stopped", nil))
		}
	}
}

func queryServerStatus(port string) (serverStatusResponse, int, error) {
	port = strings.TrimSpace(strings.Split(port, ",")[0])
	client := &http.Client{Timeout: 5 * time.Second}
	var lastErr error
	for _, host := range []string{"127.0.0.1", "[::1]"} {
		request, err := http.NewRequest(http.MethodGet, "http://"+host+":"+port+"/server/healthz", nil)
		if err != nil {
			return serverStatusResponse{}, 0, err
		}
		request.Header.Set("Accept", "application/json")
		response, err := client.Do(request)
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		closeErr := response.Body.Close()
		if readErr != nil {
			return serverStatusResponse{}, 0, readErr
		}
		if closeErr != nil {
			return serverStatusResponse{}, 0, closeErr
		}
		var status serverStatusResponse
		if err := json.Unmarshal(body, &status); err != nil {
			return serverStatusResponse{}, 0, fmt.Errorf("decode health response: %w", err)
		}
		return status, response.StatusCode, nil
	}
	return serverStatusResponse{}, 0, lastErr
}

func executableName() string {
	if len(os.Args) == 0 {
		return "anime"
	}
	return filepath.Base(os.Args[0])
}
