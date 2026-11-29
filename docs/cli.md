# CLI reference

The companion `anime-cli` binary reads quotes from the public API. It can also send an owner or operator API token for authenticated endpoints and update downloads.

```sh
anime-cli --server https://YOUR_SERVER random
anime-cli --server https://YOUR_SERVER list
anime-cli --server https://YOUR_SERVER search "fullmetal alchemist"
anime-cli --server https://YOUR_SERVER status
```

## Commands and options

| Command or flag | Behavior |
|---|---|
| `random` | Fetch one random quote. |
| `list` | Fetch and display the quote collection. |
| `search QUERY` | Search quote text, anime titles, and character names. |
| `status` | Check the server health endpoint and display its health status. |
| `--server URL` | Select the API server for this invocation. |
| `--config NAME` | Select a named profile or an explicit configuration file path. |
| `--token TOKEN`, `--token-file FILE` | Authenticate with a bearer token; the file option reads a protected file. |
| `--output FORMAT`, `--format FORMAT` | Choose `table`, `json`, `yaml`, `plain`, or `csv` output. |
| `--color` | Select `auto`, `yes`, or `no`; `auto` respects terminal support and `NO_COLOR`. |
| `--lang CODE` | Select a supported locale, or `auto` to use configured/system language detection. |
| `--update` | Choose `check` to check for an update or `yes` to download, verify, and install one. |
| `--shell completions SHELL` | Print completions for bash, zsh, fish, sh, dash, ksh, or PowerShell. |
| `--shell init SHELL` | Print the shell initialization command for completions. |
| `--debug` | Print request diagnostics to standard error. |
| `-h`, `--help` | Print localized usage, options, and commands. |
| `-v`, `--version` | Print version, commit, and build date. |

With no command, an interactive terminal can open the quote browser TUI. Without an interactive terminal, provide a command and a configured server.

`--server URL` overrides `ANIME_SERVER_PRIMARY`, which overrides `server.primary` in the user-scoped `cli.yml`. Use `--config PROFILE` to select a named profile (`PROFILE.yml`) or an explicit YAML path. First run creates user-only config/data/cache/log directories and a 0600 config file. With no command and no configured server, an interactive terminal prompts for the server URL, tests `/api/v1/server/healthz`, and saves a working URL before opening the quote browser TUI. Enter `q` to cancel. A no-command invocation without a terminal still requires a configured server. The TUI is enabled by default and can be disabled with `tui.enabled: false`; its theme comes from `tui.theme` (`dark`, `light`, or `system`).

Set authentication in `cli.yml` or for one invocation with `--token TOKEN`. Use `--token-file FILE` to read a token from a protected file; the file is trimmed and never copied into `cli.yml`. Precedence is `--token`, `--token-file`, `auth.token_file`, then `auth.token`. The CLI sends the bearer token with API requests and does not print it in diagnostics.

```yaml
auth:
  token: ""
  token_file: /secure/path/anime-token
```

`--output`/`--format` accepts `table`, `json`, `yaml`, `plain`, or `csv`; the default is selected by `output.format` in `cli.yml` and can be overridden with `ANIME_OUTPUT_FORMAT`. Server API version, timeout, retry count, and retry delay are configurable under `server`. Quote-list and search responses are cached in the user cache directory according to `cache.enabled`, `cache.ttl`, and `cache.max_size`; random quotes and health status are always fetched live. The CLI writes a private `cli.log` file in the user log directory; `logging.level`, `logging.file`, `logging.max_size`, and `logging.max_files` configure its verbosity and rotation. `--color` respects `NO_COLOR`. `--lang` accepts any supported locale, sends it in `Accept-Language` on API and TUI requests, and falls back to English for unsupported values. With `--lang auto` (the default), the client uses `lang` in `cli.yml`, then `LC_ALL`, then `LANG`, then English. Use `--shell completions [bash|zsh|fish|sh|dash|ksh|powershell|pwsh]` or `--shell init [SHELL]` for shell integration.

Set the language in the user-scoped `cli.yml` with a top-level value:

```yaml
lang: fr
```

The setup prompts and main TUI labels are translated for English, Spanish, French, German, Italian, and Arabic, matching the complete embedded locale set.

## Environment variables

| Variable | Purpose |
|---|---|
| `ANIME_SERVER_PRIMARY` | Default server URL when `--server` is absent; the command-line flag wins over this value. |
| `ANIME_SERVER_API_VERSION` | Override the API version from `cli.yml`. |
| `ANIME_SERVER_TIMEOUT` | Override the HTTP timeout duration. |
| `ANIME_SERVER_RETRY` | Override the retry count with a non-negative integer. |
| `ANIME_SERVER_RETRY_DELAY` | Override the delay between retries. |
| `ANIME_OUTPUT_FORMAT` | Override the configured output format unless `--output` or `--format` is supplied. |
| `ANIME_COLOR` | Override configured color output unless `--color` is supplied. |
| `ANIME_DEBUG` | Enable request diagnostics when set to `true` or `1`; `--debug` also enables diagnostics. |
| `LC_ALL`, `LANG` | System locale used when `--lang auto` and no configured language is set. |
| `NO_COLOR`, `TERM` | Standard terminal controls for color output; a non-empty `NO_COLOR` or `TERM=dumb` disables ANSI styling unless explicitly overridden by `--color yes`. |

The CLI checks `/api/autodiscover` on each invocation. An available update prompts in an interactive terminal; scripts continue without changing the installed binary. Check or install explicitly with:

```sh
anime-cli --update check
anime-cli --update yes
```

Updates download the current platform artifact over HTTPS, verify its SHA-256 against discovery metadata, replace the running executable atomically, and restart with the original arguments. The serving instance publishes operator-provisioned release assets from `{data_dir}/cli` by default (configurable with `cli.binary_download.dir`): copy the platform binaries plus `version.txt` and `sha256.txt` from a release into that directory. The server does not fetch or build CLI binaries; an empty or invalid asset directory advertises no update. If the server sets `cli_min_version` above the installed version, normal CLI requests are refused and `--update yes` is required.
