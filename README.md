<p align="center">
  <img src="web/public/brand/logo-horizontal.svg" alt="TreeAgent (tree)" width="260" />
</p>

<p align="center">
  <strong>World is a Tree.</strong><br />
  Self-hosted, browser-based coding agent harness
</p>

<p align="center">
  <img src="web/public/brand/badges/go.svg" alt="Go 1.27+" />
  <img src="web/public/brand/badges/bun.svg" alt="Bun web UI" />
  <img src="web/public/brand/badges/single-binary.svg" alt="single binary" />
</p>

TreeAgent (`tree`) is a self-hosted, browser-based coding agent harness: Branch → Thread → SubThread delegation, with pixel trees whose shape is the state. A Go backend runs the agent loop, tool execution, and model-provider integrations, while a React web UI is served locally (optionally behind a desktop tray icon). In release builds the production frontend is embedded into a single binary built without CGO. The `find`, `grep`, and `ast_grep` / `ast_outline` tools use separately managed `fd`, `rg`, and `ast-grep` binaries; see [Managed `fd` / `rg` / `ast-grep` binaries](#managed-fd--rg--ast-grep-binaries).

## Features

- **Browser UI with a full coding workbench** — streaming chat with markdown, reasoning, and tool blocks; attachments and image input; built-in terminal (xterm.js); git status/diff/pull/push; light and dark themes.
- **Rich composer** — inline formatting, code-block paste handling, input history (`↑`/`↓`), per-thread draft persistence, selection quoting, `@` file-path completion, and slash commands.
- **Multi-provider support** — `chat`, `responses`, and `anthropic` protocol adapters; structured model profiles with context window, max output, thinking options, and parallel tool-call settings; model fetching from gateways; per-thread thinking effort and provider/model switching.
- **Built-in agent tools** — `read`, `ls`, `find`, `write`, `edit`, `grep`, `ast_grep`, `ast_grep_test`, `ast_grep_debug`, `ast_outline` (structural AST search, rule testing, pattern debugging, and outline maps), `exec` (foreground and background jobs), `spawn` (sub-threads), and `codemode` (compose many tool calls in one JS round trip).
- **Remote MCP tools** — Streamable HTTP MCP servers configured in `~/.config/tree/mcp.toml` are exposed to the model as `mcp_<server>_<tool>`.
- **Project-aware prompting** — injects `AGENTS.md`, discovers skills under `.agents/skills`, and expands slash commands from `.agents/commands/*.md`.
- **Hierarchical delegation** — `Branch → Thread → SubThread` with bounded concurrency, durable wake-up queues, and explicit merge/acceptance.
- **Persistence and recovery** — branches, threads, messages, drafts, token usage, and background jobs are stored as JSON; interrupted turns resume after a restart.
- **Desktop and headless modes** — tray mode for local desktops, headless `tree web` for remote/SSH servers, plus built-in update and rollback in Settings.

## Screenshots

Light and dark themes (fresh workspace):

![TreeAgent UI — light theme](docs/screenshots/ui-light.png)

![TreeAgent UI — dark theme](docs/screenshots/ui-dark.png)

## Core Concepts

TreeAgent organizes work in three levels:

| Level | Role |
|---|---|
| **Branch** | A scheduling domain bound to a single workspace directory. It groups threads and never runs the model itself. |
| **Thread** | The main agent unit: owns a conversation, runs tools, and can spawn SubThreads. Thread kinds are `worker` (full toolset), `explorer` (read-only research), and `reviewer` (reviews the task read-only and puts an approve/request_changes recommendation in its Summary). |
| **SubThread** | Delegated child task created via the `spawn` tool. It receives only a title and workspace path constraints — not the parent's full history — and returns only a `Summary`. It never merges back automatically. |

Key constraints:

- All threads in a branch share the same on-disk checkout; workspaces are path anchors, not copies.
- A Thread can have at most 4 running SubThreads and 4 running background `exec` jobs at a time.
- Tool calls run fully automatically under the user's OS permissions; there is no approval prompt and no path sandbox (paths outside the workspace are read/written with the same OS permissions).
- A finished SubThread wakes its parent through a durable FIFO queue, consumed one turn at a time.
- While a turn is running, new user messages are appended as *steer* input and consumed at the next iteration boundary; hard stops use an interrupt.

## Requirements

- [Go](https://go.dev/) 1.27 or newer (for building from source)
- [Bun](https://bun.sh/) (for building the web frontend)
- A model provider endpoint compatible with the OpenAI Chat Completions, OpenAI Responses, or Anthropic Messages protocol
- `fd`, `ripgrep`, and `ast-grep` (optional): used by `find` / `grep` / `ast_grep` family; install manually, or opt in to download with `TREE_TOOLS_AUTO_DOWNLOAD=1` (see [Managed `fd` / `rg` / `ast-grep` binaries](#managed-fd--rg--ast-grep-binaries))

## Quick Start

### Prebuilt binaries

Download a release binary for your platform (`tree-darwin-arm64`, `tree-darwin-amd64`, `tree-linux-amd64`, or `tree-windows-amd64.exe`) from the GitHub Releases page.

```bash
# macOS / Linux
chmod +x ./tree-linux-amd64
./tree-linux-amd64 tray     # 桌面托盘；无显示环境（ssh/服务器）用 ./tree-linux-amd64 web
```

```powershell
# Windows (PowerShell)
.\tree-windows-amd64.exe tray
```

The release binary embeds the web frontend. `tree tray` starts the service on `http://127.0.0.1:3417` with a desktop tray icon; `tree web` runs it headless (add `--open` to open a browser).

Before the first run, create `~/.config/tree/config.toml` (see [Configuration](#configuration)). If no provider is configured, the service still starts in degraded mode so you can complete setup in the Settings page.

### Build from source

```bash
git clone https://github.com/xcrong/tree.git
cd tree

# Build the frontend
cd web
bun install
bun run lint
bun run build
cd ..

# Run in headless web mode
go run ./cmd/tree web --open
```

To build a single binary with the frontend embedded:

```bash
go build -tags release -o tree ./cmd/tree
```

On Windows, use `tree.exe` as the output name.

### Development

Two processes give you a faster frontend loop:

```bash
# Terminal 1: backend (http://127.0.0.1:3417)
go run ./cmd/tree web

# Terminal 2: Vite dev server (http://localhost:5173, proxies /api to 3417)
cd web
bun run dev
```

The backend can also be started via `scripts/dev.sh`, which builds the frontend and launches `tree web`.

Before committing, run the checks:

```bash
gofmt -l cmd internal          # must be empty
go vet ./...

cd web
bun run lint                   # oxlint + CSS checks
bun run build                  # tsc --noEmit && vite build
```

## CLI Reference

启动模式一律由子命令显式指定：`tree` 不带子命令只打印用法。

```text
tree web [flags]                 Start the web service without a tray icon
tree tray [flags]                Start the desktop tray + web service, without opening a browser
tree open <path> [flags]         Create a Branch bound to <path> on a running server
tree --version                   Print the version
```

Common flags for `web` / `tray`:

| Flag | Default | Description |
|---|---|---|
| `--addr` | `127.0.0.1:3417` | Listen address (`host:port`); non-loopback values (`:port`, `0.0.0.0`) are refused unless `--allow-remote` is set |
| `--port` | `0` | Override the port portion of `--addr` (`0` = use `--addr`'s port) |
| `--allow-remote` | `false` | Allow a non-loopback listen address. The service has no authentication: anyone who can reach it can read/write workspace files and run commands |
| `--trusted-host` | none | Extra Host names treated as this service's own (reverse proxy / custom domain). By default only IP literals and `localhost` are accepted for browser requests |
| `--static` | auto | Static frontend directory (falls back to embedded dist, then a hint page) |
| `--open` | `false` | Open the browser once the server is ready (`tree web` only; `tree tray` never opens a browser by design) |

`tree open` connects to a running server at `127.0.0.1:3417` by default (use `--addr` / `--port` to change it) and accepts `--name` for the branch title. It is intended for headless servers where no native folder picker is available. If the server is unreachable, the branch is written directly to local storage and appears on the next startup.

## Configuration

All configuration lives under `~/.config/tree/`.

### `config.toml`

Defines providers, model profiles, and defaults:

```toml
[providers.mygateway]
kind = "chat"                                  # Default endpoint format: chat | responses | anthropic
base_url = "https://api.example.com/v1"
api_key_env = "MY_GATEWAY_KEY"                 # One of: api_key, api_key_env, api_key_file

[[providers.mygateway.model_profiles]]
id = "my-model"
kind = "responses"                             # Optional per-model override
context_tokens = 200000
max_output_tokens = 32000
thinking_options = ["low", "medium", "high"]   # First entry is the model default
parallel_tool_calls = true

[defaults]
provider = "mygateway"                         # Restored on restart
model = "my-model"                             # Must match a model_profiles id
llm_judge_continue = false                     # Experimental: LLM-judged continuation (default off)
```

Notes:

- API keys can be supplied via `api_key` (plaintext, allowed but discouraged), `api_key_env` (environment variable name), or `api_key_file` (path to a file containing the key).
- Provider-level `kind` is the default; a model profile's own `kind` takes precedence. If the provider-level `kind` is omitted, every model profile must specify one.
- `[defaults.kinds.worker]`, `[defaults.kinds.explorer]`, and `[defaults.kinds.reviewer]` optionally set per-kind provider/model defaults.
- `[defaults].llm_judge_continue` (default `false`; toggle in Settings → General) enables the experimental LLM termination judge: when a turn ends with no tool calls, the same model is asked once more whether the work is actually unfinished, and the turn auto-continues if so. Deterministic continuations (colon ending, truncated output, empty body, unknown-tool notice) stay on either way.
- Legacy keys such as `default_model` or `models` are ignored.

### `mcp.toml`

Remote MCP servers use Streamable HTTP:

```toml
[mcp_servers.exa]
url = "https://mcp.exa.ai/mcp"
enabled = true                                  # Omitted = enabled
headers = { "x-api-key" = "..." }
```

On first start, a built-in Exa preset may be seeded automatically when this file does not exist.

### Data locations

| Path | Contents |
|---|---|
| `~/.config/tree/config.toml` | Providers, model profiles, defaults |
| `~/.config/tree/mcp.toml` | Remote MCP servers |
| `~/.local/share/tree/threads/` | Branches, threads, messages, drafts, background-job metadata |
| `~/.local/share/tree/log/` | Structured logs (`tree-*.log`, rotated, older than 7 days pruned) |
| `~/.local/share/tree/bin/` | Cached `fd` / `rg` / `ast-grep` binaries managed by TreeAgent (override `PATH`; Windows uses versioned filenames like `fd-v10.5.2.exe`) |

### Managed `fd` / `rg` / `ast-grep` binaries

`find`, `grep`, and the `ast_grep` family need [`fd`](https://github.com/sharkdp/fd), [`ripgrep`](https://github.com/BurntSushi/ripgrep), and [`ast-grep`](https://github.com/ast-grep/ast-grep). TreeAgent resolves them in order:

1. `~/.local/share/tree/bin/` (`fd` / `rg` / `ast-grep`, or versioned `fd-v10.5.2.exe` / `rg-16.0.0.exe` / `ast-grep-0.51.4.exe` on Windows) — TreeAgent's own cache, **takes priority over `PATH`**.
2. System `PATH` (`fd` or `fdfind` for find; `rg` for grep; `ast-grep` for the ast-grep family — never `sg`, which collides with Linux `setgroups`).
3. If neither exists, TreeAgent reports an actionable error (manual install paths plus the opt-in switch below) — it does **not** download on its own. Setting `TREE_TOOLS_AUTO_DOWNLOAD=1` (`true` / `yes` also work) enables a one-time download of the official GitHub release asset for the current platform (`GOOS/GOARCH`: macOS, Linux, Windows × `amd64`/`arm64`) into the tools directory, verified against an embedded SHA256 checksum before installation. Later calls reuse the cache without network traffic.

Network use is **opt-in and lazy**: downloads only happen when `TREE_TOOLS_AUTO_DOWNLOAD=1` is set, and then only on the first `find` / `grep` / ast-grep tool that finds neither a cached nor a system binary (a few MB). Startup and unrelated tools never fetch anything. Downloads have bounded connect (10s), response-header (15s), and per-download (120s) budgets; transient HTTP errors (408/425/429/5xx) and transport errors are retried up to 3 attempts with short backoff (100ms, 200ms). Acquiring the per-tool lock plus downloading/installing shares a 150s budget (120s download + 30s install grace); a per-tool lock prevents simultaneous downloads for the same asset. Caller cancellation can impose a shorter deadline, including the 60s codemode timeout.

- **Offline / air-gapped**: the default is already no-download; set `TREE_OFFLINE=1` (`true` / `yes` also work) to additionally hard-disable downloads even when `TREE_TOOLS_AUTO_DOWNLOAD=1` is set; put `fd`/`fdfind`, `rg`, and `ast-grep` in `PATH` or copy them into the tools directory manually. Offline mode, HTTP failures, checksum mismatches, and unsupported platforms produce an actionable error instead of silently switching search implementation.
- **Windows `fd` compatibility**: Windows `fd` older than `10.5.1` silently fails on path-separator globs ([sharkdp/fd#2067](https://github.com/sharkdp/fd/issues/2067)), so the tools directory, `PATH`, and every freshly downloaded `fd` (before installation) are checked with `fd --version` (3s probe timeout, honoring cancellation) and must be `>= 10.5.1`. An old, unparseable, hung, or failed-probe binary is rejected rather than silently used, and a failed first install publishes no executable; a compatible `PATH` binary or a newer manually placed executable still works offline. Overriding `TREE_TOOLS_BASE_URL` / `TREE_TOOLS_SHA256` with a local mirror or custom archive does not bypass this gate. Managed installs on Windows use versioned filenames (`fd-v10.5.2.exe`, `rg-16.0.0.exe`, `ast-grep-0.51.4.exe`) so an old in-use `fd.exe` is never overwritten.
- **`ast-grep` version gate**: the official Agent tool surface (structural search, rule testing, outline) requires `ast-grep >= 0.51.4`; the tools directory, `PATH`, and every freshly downloaded `ast-grep` on all platforms are checked with `ast-grep --version` (3s probe timeout, honoring cancellation). Older, unparseable, hung, or failed-probe binaries are rejected with an `upgrade ast-grep to >= 0.51.4` message. Its release asset is `app-<target>.zip` on every platform (no version in the filename, tag `0.51.4` without `v`, containing both `sg` and `ast-grep`); pinned SHA256 keys are version-bucketed (`<version>/<asset>`) because asset names repeat across versions, while `TREE_TOOLS_SHA256` still overrides by asset name. The exposed tools are read-only by construction: rewrite/update/interactive/custom-language/config flags are never passed.
- **Custom directory**: `TREE_TOOLS_DIR` overrides `~/.local/share/tree/bin`. TreeAgent never touches `~/.pi`, never installs into system directories, and never modifies `PATH`.
- **Mirrors / tests**: `TREE_TOOLS_BASE_URL` overrides `https://github.com` (the `/<repo>/releases/download/...` layout must be preserved), and `TREE_TOOLS_SHA256=<asset>=<sha256>[,<asset>=<sha256>]` overrides the pinned checksum for custom assets. Versions are pinned (`fd v10.5.2`, `ripgrep 16.0.0`, `ast-grep 0.51.4`) with official SHA256 checksums embedded, so a mirror serving modified archives is rejected unless checksums are explicitly overridden.
- **Unsupported platforms**: Android/Termux (Bionic libc is incompatible with Linux binaries) and other OS/arch combinations need `fd`, `ripgrep`, and `ast-grep` installed via the system package manager (e.g. `pkg install fd ripgrep`).

Intentional differences from Pi: Pi resolves `releases/latest` dynamically and extracts with external `tar`/`unzip`/PowerShell at TUI startup; TreeAgent pins exact versions and checksums, extracts in pure Go (only the expected binary entry; symlinks, absolute paths and `..` entries are rejected), and downloads lazily when a tool actually needs the binary.

## Project Layout

```text
cmd/tree/            CLI entry point, server bootstrap, tray, updater, offline branch open
internal/
  domain/            Branch / Thread / SubThread / message models and persistent store
  engine/            Agent loop, spawning, steering, compaction, background jobs, resume
  providers/         chat / responses / anthropic adapters and config parsing
  tools/             Built-in tool registry and execution (files, exec, spawn, codemode)
  prompt/            System prompt assembly, AGENTS.md, skills, slash commands
  mcp/               Streamable HTTP MCP client and configuration
  transport/         HTTP API, SSE event stream, terminals, static hosting
  providerctl/       Provider switching and model discovery orchestration
  guard/             Release red-line gates as tests (file <1000 lines, layered import checks)
  events/            Event bus
  filewrite/         Safe file writing helpers
  logging/           Structured logging setup
  textutil/          Text utilities
  version/           Version source (kept in sync with root VERSION)
web/                 React + TypeScript + TipTap frontend (Bun, Vite, oxlint)
scripts/             Development helper scripts
changelogs/          Per-version release notes
```

The backend exposes a small HTTP API under `/api/` (branches, threads, providers, MCP, git, terminals, events, updates). The frontend communicates with the backend exclusively through these endpoints.

## Further Documentation

- [`BRAND.md`](BRAND.md) — brand naming, voice, brand line, and visual source pointers
- [`AGENTS.md`](AGENTS.md) — engineering conventions and architectural invariants
- [`web/DESIGN_SYSTEM.md`](web/DESIGN_SYSTEM.md) — UI design tokens and styling rules
- [`changelogs/`](changelogs/) — per-version release notes
