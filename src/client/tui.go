package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	commonoutput "github.com/apimgr/anime/src/common/output"
	"github.com/apimgr/anime/src/common/theme"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type tuiModel struct {
	serverURL  string
	token      string
	apiVersion string
	timeout    string
	lang       string
	theme      string
	mouse      bool
	unicode    bool
	width      int
	height     int
	query      string
	searching  bool
	loading    bool
	message    string
	quotes     []quoteRecord
}

type quoteRecord struct {
	Anime     string `json:"anime"`
	Character string `json:"character"`
	Quote     string `json:"quote"`
}

type apiEnvelope struct {
	Data json.RawMessage `json:"data"`
}

type quotesLoaded struct {
	quotes []quoteRecord
	err    error
}

func runTUI(serverURL, apiVersion, timeout, lang, theme string, mouse, unicode bool, token string) error {
	options := []tea.ProgramOption{tea.WithAltScreen()}
	if mouse {
		options = append(options, tea.WithMouseCellMotion())
	}
	_, err := tea.NewProgram(tuiModel{serverURL: serverURL, token: token, apiVersion: apiVersion, timeout: timeout, lang: lang, theme: theme, mouse: mouse, unicode: unicode, width: 80, height: 24}, options...).Run()
	return err
}

func (m tuiModel) Init() tea.Cmd { return m.load("random", "") }

func (m tuiModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := message.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case quotesLoaded:
		m.loading = false
		if msg.err != nil {
			m.message = msg.err.Error()
			return m, nil
		}
		m.quotes, m.message = msg.quotes, cliQuoteCount(m.lang, len(msg.quotes))
	case tea.KeyMsg:
		if m.searching {
			switch msg.String() {
			case "esc":
				m.searching = false
			case "enter":
				m.searching = false
				m.loading = true
				return m, m.load("search", m.query)
			case "backspace", "ctrl+h":
				if len(m.query) > 0 {
					m.query = m.query[:len(m.query)-1]
				}
			default:
				if len(msg.String()) == 1 {
					m.query += msg.String()
				}
			}
			return m, nil
		}
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "r":
			m.loading = true
			return m, m.load("random", "")
		case "l":
			m.loading = true
			return m, m.load("list", "")
		case "/":
			m.searching = true
			m.query = ""
		case "?":
			m.message = cliText(m.lang, "tui_help")
		}
	}
	return m, nil
}

func (m tuiModel) View() string {
	width := m.width
	if width < 20 {
		width = 20
	}
	if width > 120 {
		width = 120
	}
	title := cliText(m.lang, "tui_title")
	if commonoutput.ColorEnabled(nil) {
		palette := theme.GetTerminalPalette(m.theme)
		style := lipgloss.NewStyle().Foreground(lipgloss.Color(palette.Primary)).Bold(true)
		title = style.Render(title)
	}
	body := []string{title, cliText(m.lang, "tui_server") + ": " + m.serverURL, ""}
	if m.searching {
		cursor, separator := "▏", " · "
		if !m.unicode {
			cursor, separator = "_", " | "
		}
		body = append(body, cliText(m.lang, "tui_search")+": "+m.query+cursor, cliText(m.lang, "tui_search_enter")+separator+cliText(m.lang, "tui_search_cancel"))
	}
	if m.loading {
		loading := cliText(m.lang, "tui_loading")
		if !m.unicode {
			loading = strings.ReplaceAll(loading, "…", "...")
		}
		body = append(body, loading)
	} else {
		visible := m.quotes
		maxItems := m.height - 7
		if maxItems < 1 {
			maxItems = 1
		}
		if len(visible) > maxItems {
			visible = visible[:maxItems]
		}
		for _, quote := range visible {
			line := fmt.Sprintf("%s\n— %s · %s", quote.Quote, quote.Character, quote.Anime)
			border := lipgloss.RoundedBorder()
			if !m.unicode {
				border = lipgloss.NormalBorder()
			}
			body = append(body, lipgloss.NewStyle().Width(width-4).Border(border).Padding(0, 1).Render(line), "")
		}
		if len(m.quotes) > len(visible) {
			body = append(body, cliTextFormat(m.lang, "tui_showing", map[string]string{"visible": fmt.Sprint(len(visible)), "total": fmt.Sprint(len(m.quotes))}))
		}
	}
	body = append(body, m.message, cliText(m.lang, "tui_help"))
	lines := strings.Join(body, "\n")
	if m.height > 0 {
		return lipgloss.NewStyle().Width(width).MaxHeight(m.height).Render(lines)
	}
	return lines
}

func (m tuiModel) load(action, query string) tea.Cmd {
	return func() tea.Msg {
		version := m.apiVersion
		if version == "" {
			version = "v1"
		}
		endpoint := "/api/" + version + "/random"
		params := url.Values{}
		if action != "random" {
			endpoint = "/api/" + version + "/quotes"
		}
		if action == "search" {
			params.Set("q", query)
		}
		base, err := url.Parse(m.serverURL)
		if err != nil {
			return quotesLoaded{err: cliError(m.lang, "server_url", nil)}
		}
		base.Path = strings.TrimRight(base.Path, "/") + endpoint
		base.RawQuery = params.Encode()
		request, err := http.NewRequest(http.MethodGet, base.String(), nil)
		if err != nil {
			return quotesLoaded{err: cliError(m.lang, "operation_failed", map[string]string{"operation": "create quote request", "error": err.Error()})}
		}
		request.Header.Set("User-Agent", projectName+"-cli/"+Version)
		request.Header.Set("Accept-Language", m.lang)
		if m.token != "" {
			request.Header.Set("Authorization", "Bearer "+m.token)
		}
		timeout, err := time.ParseDuration(m.timeout)
		if err != nil || timeout <= 0 {
			timeout = 30 * time.Second
		}
		response, err := (&http.Client{Timeout: timeout}).Do(request)
		if err != nil {
			return quotesLoaded{err: cliError(m.lang, "request_failed", map[string]string{"error": err.Error()})}
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode < 200 || response.StatusCode >= 300 {
			return quotesLoaded{err: cliError(m.lang, "http_status", map[string]string{"status": fmt.Sprint(response.StatusCode)})}
		}
		var envelope apiEnvelope
		if err := json.NewDecoder(io.LimitReader(response.Body, 10<<20)).Decode(&envelope); err != nil {
			return quotesLoaded{err: cliError(m.lang, "invalid_json", map[string]string{"error": err.Error()})}
		}
		if action == "random" {
			var quote quoteRecord
			if err := json.Unmarshal(envelope.Data, &quote); err != nil {
				return quotesLoaded{err: cliError(m.lang, "invalid_json", map[string]string{"error": err.Error()})}
			}
			return quotesLoaded{quotes: []quoteRecord{quote}}
		}
		var quotes []quoteRecord
		if err := json.Unmarshal(envelope.Data, &quotes); err != nil {
			return quotesLoaded{err: cliError(m.lang, "invalid_json", map[string]string{"error": err.Error()})}
		}
		return quotesLoaded{quotes: quotes}
	}
}
