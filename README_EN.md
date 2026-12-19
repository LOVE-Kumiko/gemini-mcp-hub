<p align="right">
  <a href="./README.md">简体中文</a> | <strong>English</strong>
</p>

<div align="center">

<img src="./internal/admin/gemini-chan.png" width="112" height="112" alt="Gemini MCP Hub" />

# Gemini MCP Hub

**Zero-Dependency Go Single-Binary MCP Server — Give Gemini Web, Desktop & Mobile Full Local Dev & Computer Use Capabilities on Windows**

<p>
  <strong>~8.7 MB</strong> single <code>.exe</code> · <strong>&lt; 2 MB</strong> idle RAM · Free permanent Cloudflare Workers tunnel<br/>
  30 native local tools · Visual image/video self-check & 1-click preview · Windows System Tray + Local Mission Control UI
</p>

<p>
  <a href="./docs/SKILL-PROMPT.md">Recommended Gemini Skill Prompt</a> ·
  <a href="./cf-worker/worker.js">Cloudflare Worker Relay</a> ·
  <a href="https://github.com/shamisen-dev/gemini-mcp-hub/releases">Latest Releases</a>
</p>

</div>

---

## Screenshots

> Runs strictly on loopback `http://127.0.0.1:28791` (left-click the Windows system tray icon to open), with built-in Light & Dark themes.

<p align="center">
  <img src="./docs/screenshots/dashboard-light.png" alt="Gemini MCP Hub Dashboard - Light Mode" width="100%" />
</p>

| Dark Mode (Night Aurora) | 30 Native Tools & Directory Whitelist |
| :---: | :---: |
| <img src="./docs/screenshots/dashboard-dark.png" alt="Gemini MCP Hub Dashboard - Dark Mode" width="100%" /> | <img src="./docs/screenshots/tools-grid.png" alt="Gemini MCP Hub Tools Matrix & Allowed Roots" width="100%" /> |

---

## Highlights

- **Ultra-Lightweight Native Go Single Binary (~8.7 MB)**: No Node.js, no Python runtime, no Docker, no `cloudflared` binary required. Runs as **1 process** using **< 2 MB idle RAM** (~5–6 MB active).
- **Free Permanent HTTPS URL (Zero Custom Domain Needed)**: Ships with a tiny Cloudflare Workers + SQLite Durable Object WebSocket relay (`cf-worker/`) that runs on the Cloudflare Free Plan and gives you a **permanent `*.workers.dev` URL** that never changes across reboots, with 15s keepalive ping for instant wake-from-sleep reconnect.
- **30 Native High-Impact Tools**:
  - **Files & Multi-Core Search (9)**: `list_dir`, `read_file` (automatically inspects local images & video storyboards too), `batch_read` (up to 10 files/call), `code_outline` (pure-Go symbol extractor), `write_file` (auto UTF-8 BOM for `.ps1`), `edit_file`, `find_files`, parallel `grep_search`, and `fs_manage` with automatic rollback checkpoints.
  - **Visual Self-Check & 1-Click Media Preview (1)**: `preview_media` visually inspects local images or extracts a timestamped multi-frame storyboard contact sheet from local videos so Gemini actually *sees* its own output before replying — AND publishes a 128-bit token-gated Preview Page (`/v/<token>`, supporting HTTP Range MP4 streaming, lightbox zoom, and 1-click Explorer reveal on PC) so you can view images or play videos directly from Gemini's answer in one click!
  - **Agentic Boosters (4)**: `project_bootstrap` (1-shot project tree + Git + manifests + memory), `run_pipeline` (up to 10 local steps in 1 round-trip), `edit_and_verify` (auto-rollback on test failure), and `local_memory` (persistent cross-chat `MEMORY.md`).
  - **Auto-Backgrounding Execution & Process Management (6)**: `run_shell` & `run_script` finish synchronously if under 25s and **automatically background after 25s** returning a `job_id` so long builds never hit cloud 60s HTTP timeouts (`job_status` waits/tracks cleanly). Includes persistent UTF-8 `terminal_session`, `system_inspect`, and `manage_process` (with port filtering, `show_window` for visible GUI apps, `log_file` capture, and `wait_port` readiness/crash detection).
  - **Desktop & Browser Computer Use (6)**: Native Win32 `desktop_list_windows` (~1 ms, with `is_foreground`, `is_minimized`, `z_order`), `desktop_screenshot` (coordinate ruler grid + `save_path` + `publish_preview` + region-scoped `include_ocr`), offline UTF-8 WinRT `desktop_ocr_find` (full-screen or region-scoped), `desktop_input` (20-step GUI macros with verified `focus_window` and `abort_on_focus_fail` safety), `desktop_clipboard`, and occlusion-proof pure-Go CDP `browser_control` (Set-of-Mark `[1][2][3]`, 20-step `steps` batch macros with `<select>` support, Retina `dpr` / responsive `set_viewport`, automatic JS console error capture & `dom_audit`, `screenshot(save_path)` 1-click preview, and clean `close`).
  - **Git & Diagnostics (4)**: `git_inspect`, `git_action` (`init -b`, `checkout -b`, `branch -M`, auto-identity commits), optional local CLI dispatcher, and `hub_logs`.
- **Windows System Tray + Loopback Mission Control (`http://127.0.0.1:28791`)**: Live tunnel status, per-tool latency leaderboard, dual-format rotating logs (`5 MB × 5`), live directory whitelist editor, 1-click checkpoint rollback, instant Read-Only / Disable-Shell kill switches, and 2-click secret URL rotation.

---

## Architecture

```mermaid
flowchart LR
  G["Gemini Web / Desktop / Mobile"] -- "HTTPS MCP (Streamable HTTP POST)" --> CF["Cloudflare Workers + SQLite Durable Object<br/>Permanent *.workers.dev"]
  CF <-- "Persistent WSS Tunnel (15s ping / instant wake reconnect)" --> HUB["gemini-mcp-hub.exe (Single Native Go Process)<br/>127.0.0.1:28790"]
  HUB --> T1["Files / Parallel Search / Checkpoints & Git"]
  HUB --> T2["Auto-Background Shell / Persistent Terminal / Scripts"]
  HUB --> T3["Win32 Coordinate-Grid Screenshot / OCR / GUI Macros"]
  HUB --> T4["Chrome/Edge CDP Set-of-Mark"]
  HUB --> UI["Loopback Dashboard 127.0.0.1:28791<br/>+ Windows System Tray"]
```

---

## Quick Start (3 Steps · Zero CLI Required)

> **No Node.js, Go, Python, or manual JSON editing needed.**

### Step 1: 1-Click Deploy Your Free Permanent Cloudflare Relay
Click the button below, sign in to your free Cloudflare account (**no custom domain needed**), enter any password you choose for `RELAY_ADMIN_TOKEN`, and click **Deploy**:

<p>
  <a href="https://deploy.workers.cloudflare.com/?url=https://github.com/shamisen-dev/gemini-mcp-hub/tree/main/cf-worker" target="_blank">
    <img src="https://deploy.workers.cloudflare.com/button" alt="Deploy to Cloudflare" />
  </a>
</p>

Copy your permanent URL (e.g. `https://gemini-mcp-relay.<your-subdomain>.workers.dev`) and the token you set.

### Step 2: Download & Double-Click `gemini-mcp-hub-windows-amd64.exe`
1. Download `gemini-mcp-hub-windows-amd64.exe` from [GitHub Releases](https://github.com/shamisen-dev/gemini-mcp-hub/releases) into a permanent folder (e.g. `D:\Tools\gemini-mcp-hub\`).
2. **Double-click it** — it starts silently in the Windows System Tray (no console window) and automatically opens the built-in **Web Setup Wizard**:
   - Paste your Cloudflare URL & token and click **Save & Connect**.
   - Flip the **Start on Windows Login** toggle right in the dashboard so it reconnects automatically after reboots.
   - Manage your allowed folders visually under the **Tools & Roots** tab.

### Step 3: Paste 1 URL into Gemini
1. Click **Copy Endpoint** in the top-right of the dashboard.
2. Open **Gemini Web/Desktop → Settings → Connected Apps (Connectors) → `+ Custom`**, paste the URL (leave OAuth Client ID & Secret blank), save, and set all tools to **Allow**.
3. **Important Gemini Web Tip**: When starting a new chat on Gemini Web, switch from **Chat** to **Tasks mode** before `@`-mentioning your custom connector (standard Chat mode does not mount custom MCP connectors). Optionally create an ASCII-named Gemini Skill (e.g. `local-dev-agent`) using [docs/SKILL-PROMPT.md](./docs/SKILL-PROMPT.md).

<details>
<summary>Advanced: CLI Worker Deployment & Building from Source</summary>

```powershell
# Deploy Cloudflare relay via Wrangler CLI
cd cf-worker
npx wrangler login
npx wrangler deploy
npx wrangler secret put RELAY_ADMIN_TOKEN

# Build single-binary Windows executable from source (Go 1.24+)
go build -trimpath -ldflags="-s -w -H=windowsgui" -o gemini-mcp-hub.exe ./cmd/mcp-hub
```
</details>

---

## Security Model

- **Strict Directory Whitelist**: Blocks paths outside `allowedRoots`, symlink escapes, UNC/device prefixes (`\\?\`), and NTFS Alternate Data Streams (`::$DATA`).
- **Sensitive Path Protection & Secret Shield**: Hard-blocks `.ssh`, `.aws`, `.gnupg`, browser credential databases, and `config.json`; automatically redacts common API keys, tokens, and private keys in tool outputs and logs.
- **Loopback-Only Dashboard**: `:28791` binds strictly to `127.0.0.1` with `Host` validation and is never exposed through the tunnel. Includes instant Read-Only Mode, Disable Shell, and 2-click Secret URL Rotation.

---

## Common CLI Commands

```powershell
.\gemini-mcp-hub.exe doctor   # Verify local MCP & remote Cloudflare tunnel health
.\gemini-mcp-hub.exe logs     # View the latest 50 runtime log entries
.\gemini-mcp-hub.exe version  # Print binary version
```

## License

[MIT](./LICENSE)
