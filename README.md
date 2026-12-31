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
  <img src="web/public/brand/badges/mit.svg" alt="MIT license" />
</p>

TreeAgent (`ta`) is a self-hosted, browser-based coding agent harness: Branch → Thread → SubThread delegation, with pixel trees whose shape is the state. The whole app ships as a single binary — Go backend, embedded React UI — so you can run it locally or on a headless server and work from the browser.

## Screenshots

![TreeAgent workbench — light theme](docs/screenshots/ui-light.png)

![TreeAgent workbench — dark theme](docs/screenshots/ui-dark.png)

Both images are drawn from the design tokens by `scripts/gen-readme-shots.mjs`.

## Get Started

1. Install the binary — one line on macOS / Linux:

```bash
curl -fsSL https://tree.xcrong.me/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://tree.xcrong.me/install.ps1 | iex
```

Both fetch the latest release binary matching your platform (`tree-darwin-arm64`, `tree-darwin-amd64`, `tree-linux-amd64`, `tree-windows-amd64.exe`), verify it against `checksums.txt` when the release provides one, and install it as `ta` on PATH (`~/.local/bin`, or `/usr/local/bin` when writable; `%LOCALAPPDATA%\Programs\tree` on Windows). The command is `ta` (not `tree`) so it does not collide with the standard `tree` directory-listing tool; release assets keep their `tree-*` names. Set `TREE_INSTALL_DIR` to install elsewhere. Scripts and downloads are served by tree's own Cloudflare Worker (`worker/`, same domain as the website) and fall back to GitHub directly when it is unreachable; the GitHub-raw URLs (`https://raw.githubusercontent.com/xcrong/tree/main/scripts/install.sh`) work as a mirror. Prefer raw binaries? Grab them from [Releases](https://github.com/xcrong/tree/releases).

2. Create `~/.config/tree/config.toml` with one provider and one model profile:

```toml
[providers.mygateway]
kind = "chat"                    # chat | responses | anthropic
base_url = "https://api.example.com/v1"
api_key_env = "MY_GATEWAY_KEY"   # or api_key / api_key_file

[[providers.mygateway.model_profiles]]
id = "my-model"
context_tokens = 200000
max_output_tokens = 32000
thinking_options = ["low", "medium", "high"]

[defaults]
provider = "mygateway"
model = "my-model"

[tools]
disabled = []                    # 关掉即拒的工具名，如 ["spawn", "ast_grep"]
```

3. Run it (with the one-line install, just `ta tray` / `ta web --open`):

```bash
chmod +x tree-linux-amd64
./tree-linux-amd64 tray     # desktop tray; headless: ./tree-linux-amd64 web --open
```

Then open `http://127.0.0.1:3417`. No provider configured yet? The service still starts in degraded mode — finish setup in Settings.

```text
ta web [--open]       # headless service (no tray icon)
ta tray               # desktop tray + service
ta open <path>        # create a Branch bound to <path> on a running server
ta --version          # print the version
```

`web` / `tray` accept `--addr`, `--port`, `--allow-remote`, `--trusted-host`, and `--static`; run `ta web --help` for details. The built-in terminal WebSocket only accepts loopback clients unless `--allow-remote` is given, so direct remote access (LAN / VPN) needs that flag for the terminal tab as well.

**Security note**: by default the service only listens on `127.0.0.1` and has no authentication. Tools run fully automatically under your OS permissions — no approval prompts, no path sandbox. `--allow-remote` exposes all of that to anyone who can reach the address, and lifts the loopback-only restriction on the terminal WebSocket too.

**Build from source** (Go 1.27+ and Bun): `cd web && bun install && bun run build && cd .. && go build -tags release -o ta ./cmd/tree`.

### Desktop app (Wails 3)

`desktop/` wraps the exact same local service in a native [Wails 3](https://v3.wails.io) window: the webview loads `http://127.0.0.1:<port>` (falling back to an ephemeral port when 3417 is taken), so REST/SSE/WebSocket/terminal stay same-origin and the React UI is unchanged. Closing the window hides it to the tray while background threads keep running; quitting from the tray menu or Cmd+Q flushes threads and stops the service. It is a separate Go module, so Wails dependencies never enter the single-binary build.

```bash
go install github.com/wailsapp/wails/v3/cmd/wails3@v3.2.0   # Wails 3 CLI (once)
scripts/build-desktop.sh                                    # four targets → desktop/dist/
```

Archives land in `desktop/dist/`: `TreeAgent-darwin-arm64.zip` / `TreeAgent-darwin-amd64.zip` (each holds `TreeAgent.app`), `TreeAgent-linux-amd64.tar.gz`, and `TreeAgent-windows-amd64.zip`. The desktop build is pure Go (`-tags purego`, `CGO_ENABLED=0`) and cross-compiles from any host. It is not code-signed — if a macOS archive was downloaded through a browser, clear quarantine with `xattr -dr com.apple.quarantine TreeAgent.app`. The desktop shell supports in-app self-update (download archive → `checksums.txt` verification → bundle/binary swap → automatic restart, keeping `.backup` for rollback); dev and local builds refuse self-update and need a fresh archive instead. Remote access works the same way as `ta web`: launch with `--addr 0.0.0.0:3417 --allow-remote` (e.g. `open -na /Applications/TreeAgent.app --args ...` on macOS; a Finder double-click keeps the default loopback-only bind), and `--trusted-host` for reverse-proxy domains. See [`desktop/README.md`](desktop/README.md).

**Optional tools**: `find`, `grep`, and the `ast_grep` family use `fd`, `ripgrep`, and `ast-grep` — install them via your package manager, or let TreeAgent fetch them on first use (cached in `~/.local/share/tree/bin`, fetched through the `tree.xcrong.me` mirror with GitHub fallback; set `TREE_OFFLINE=1` or `TREE_TOOLS_AUTO_DOWNLOAD=0` to forbid downloads). Config lives in `~/.config/tree/`, state and logs in `~/.local/share/tree/`.

## Core Concepts

| Level | Role |
|---|---|
| **Branch** | A scheduling domain bound to one workspace directory; groups threads and never runs the model. |
| **Thread** | The main agent unit: owns a conversation, runs tools, and can spawn SubThreads (`worker`, `explorer`, `reviewer`). |
| **SubThread** | Delegated child task created via `spawn`; receives only a title and workspace path constraints, returns only a `Summary`, never merges back automatically. |

- All threads in a branch share the same on-disk checkout.
- A Thread can run at most 4 SubThreads and 4 background `exec` jobs at a time.
- New messages during a running turn become *steer* input, consumed at the next iteration boundary.

## Features

- **Browser workbench** — streaming chat with markdown, reasoning, and tool blocks; image input; built-in terminal; git status/diff/pull/push; light and dark themes.
- **Multi-provider** — `chat`, `responses`, and `anthropic` adapters; model profiles with context window, output limit, thinking options, and parallel tool calls; per-thread model/thinking switching.
- **Built-in tools** — `read`, `ls`, `find`, `write`, `edit`, `grep`, `ast_grep` family, `ast_outline`, `exec` (foreground and background), `spawn` with `sub_list`/`sub_steer`/`sub_interrupt` control, `ask_user` (suspends the turn on a decision card until you answer), and `codemode`.
- **Remote MCP tools** — Streamable HTTP MCP servers configured in `~/.config/tree/mcp.toml`.
- **Project-aware prompting** — injects `AGENTS.md`, discovers skills under `.agents/skills`, expands slash commands from `.agents/commands/*.md`.
- **Persistence and recovery** — JSON-backed branches, threads, messages, drafts; interrupted turns resume after a restart.
- **Desktop and headless** — tray mode for desktops, `ta web` for remote/SSH servers, built-in update and rollback in Settings.

## Further Documentation

- [`BRAND.md`](BRAND.md) — brand naming, voice, brand line, and visual source pointers
- [`AGENTS.md`](AGENTS.md) — engineering conventions and architectural invariants
- [`web/DESIGN_SYSTEM.md`](web/DESIGN_SYSTEM.md) — UI design tokens and styling rules
- [`changelogs/`](changelogs/) — per-version release notes

## License

MIT — see [LICENSE](LICENSE).
