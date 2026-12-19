<p align="right">
  <strong>简体中文</strong> | <a href="./README_EN.md">English</a>
</p>

<div align="center">

<img src="./internal/admin/gemini-chan.png" width="112" height="112" alt="Gemini MCP Hub" />

# Gemini MCP Hub

**零依赖 Go 原生单文件 · 让网页版 / 桌面端 / 手机端 Gemini 拥有本机全能开发与 Computer Use 能力**

<p>
  仅 <strong>~9.3 MB</strong> 单文件 · 待机内存 <strong>&lt; 2 MB</strong> · 内置免费永久 Cloudflare Workers 隧道<br/>
  32 个原生本地工具 · 零打扰内核隔离桌面 + 实时侧边栏监视器 · 图片/视频自检与一键预览
</p>

<p>
  <a href="./docs/SKILL-PROMPT.md">Gemini 技能指令模板</a> ·
  <a href="./cf-worker/worker.js">Cloudflare 永久隧道源码</a> ·
  <a href="https://github.com/shamisen-dev/gemini-mcp-hub/releases">下载最新版本</a>
</p>

</div>

---

## 界面预览

> 仅监听本机回环地址 `http://127.0.0.1:28791`（单击任务栏托盘图标即开），内置浅色 / 深色双主题切换。

<p align="center">
  <img src="./docs/screenshots/dashboard-light.png" alt="Gemini MCP Hub 本机控制台 - 浅色模式" width="100%" />
</p>

| 夜间深色主题（Dark Mode） | 32 项原生技能矩阵 & 目录白名单 |
| :---: | :---: |
| <img src="./docs/screenshots/dashboard-dark.png" alt="Gemini MCP Hub 本机控制台 - 深色模式" width="100%" /> | <img src="./docs/screenshots/tools-grid.png" alt="Gemini MCP Hub 技能矩阵与目录白名单" width="100%" /> |

<p align="center">
  <img src="./docs/screenshots/sandbox-live.png" alt="AI 独立隔离桌面实时画面与侧边栏监视器" width="100%" />
</p>

---

## 为什么做这个项目？

平时使用网页版或手机端 **Gemini** 时，它无法触达你电脑里的代码仓库、终端、浏览器和桌面软件；而现有的 Node.js / Python 桥接方案往往需要装一堆依赖、挂多个后台进程，而且使用免费临时隧道每次重启电脑地址都会变。

**Gemini MCP Hub** 使用纯 **Go** 重写为单一原生 Windows 可执行文件，把 **MCP Streamable HTTP 服务端 + Cloudflare Durable Object 永久隧道客户端 + Windows 系统托盘 + 本机实时状态与日志控制台** 全部打包进一个不到 9 MB 的 `.exe` 中：

| 特性 | 传统脚本/Node 桥接方案 | **Gemini MCP Hub (Go Native)** |
| :--- | :--- | :--- |
| **部署体积** | 60–150 MB（含运行时、`node_modules`、`cloudflared`） | **~9.3 MB 单文件 `.exe`，零外部依赖** |
| **常驻进程** | 2–3 个进程，占用 40–150 MB 内存 | **1 个原生进程，待机 < 2 MB / 活跃 ~6 MB** |
| **永久公网地址** | 临时隧道重启即失效，或需购买独立域名 | **内置 Cloudflare Workers Free + SQLite DO 永久固定 `*.workers.dev`** |
| **长命令执行** | 超过云端 ~60s 超时直接断连报错 | **25 秒自动转静默后台 + `job_status` 平滑跟踪，永不超时** |
| **零打扰 Computer Use** | 全局抢前台键鼠，直接打断用户游戏/工作 | **内核级隐藏桌面 `WinSta0\GeminiSandbox` + 后台 UIA/`PrintWindow` + 默认无头/沙盒浏览器，前台物理 0 干扰** |
| **实时观看与接管** | 后台黑盒，需要登录/验证码时束手无策 | **Antigravity 同款 Chrome/Edge 原生侧边栏 (`Alt+G`) + 托盘悬浮小窗 + 置顶画中画，支持点击/打字接管与一键急停** |

---

## 架构总览

```mermaid
flowchart LR
  G["Gemini 网页 / 桌面 / 手机端"] -- "HTTPS MCP (Streamable HTTP POST)" --> CF["Cloudflare Workers + SQLite Durable Object<br/>永久固定 *.workers.dev"]
  CF <-- "常驻 WSS 加密隧道 (15s 心跳 / 休眠秒连)" --> HUB["gemini-mcp-hub.exe (单进程 Go 原生)<br/>127.0.0.1:28790"]
  HUB --> T1["文件/搜索/回滚 & Git"]
  HUB --> T2["静默后台 Shell / 持久终端 / 脚本"]
  HUB --> T3["Win32 坐标网格截屏 / OCR / 键鼠连招"]
  HUB --> T4["Chrome/Edge CDP Set-of-Mark"]
  HUB --> UI["仅本机控制台 127.0.0.1:28791<br/>+ Windows 系统托盘"]
```

---

## 32 个内置原生工具一览

| 分类 | 工具列表 | 核心亮点 |
| :--- | :--- | :--- |
| **文件与代码 (9)** | `list_dir` `read_file` `batch_read` `code_outline` `write_file` `edit_file` `find_files` `grep_search` `fs_manage` | 多核并发 `grep_search`；`read_file` 自动检视本地图片/视频；`.ps1` 自动补 UTF-8 BOM；并发零碰撞原子检查点与一键回滚 |
| **媒体自检与一键预览 (1)** | `preview_media` | 本地图片高清视觉自检、视频多帧分镜 `visual_audit` 像素+OCR 审计（覆写重渲自动 `?v=<mtime>` 清缓存）；128 位令牌保护的**一键在线预览页**（支持 MP4 流式拖动与本机一键定位文件夹） |
| **连招与记忆 (4)** | `project_bootstrap` `run_pipeline` `edit_and_verify` `local_memory` | 1 步摸清项目；1 次往返本机零延迟连跑 10 步；改码后自动跑测试、失败自动回滚；跨对话持久记忆 |
| **Git (2)** | `git_inspect` `git_action` | 非交互式安全查看状态/Diff/日志，支持 `init -b`、一步 `checkout -b`、`branch -M`、自动补齐作者信息提交与推送 |
| **终端与系统 (6)** | `run_shell` `job_status` `terminal_session` `run_script` `system_inspect` `manage_process` | 25s 自动转静默后台防云端超时；全链路 UTF-8；持久有状态 PowerShell 会话；`manage_process` 支持端口过滤、`log_file` 日志捕获与 `wait_port` 启动就绪/崩溃探测 |
| **零打扰后台桌面与隔离沙盒 (7)** | `sandbox_desktop` `window_control` `desktop_list_windows` `desktop_screenshot` `desktop_ocr_find` `desktop_input` `desktop_clipboard` | **`sandbox_desktop`** 在 Windows 内核隐藏桌面 `WinSta0\GeminiSandbox` 中独立运行真实 GUI 软件与完整 GPU Chrome（0 前台打扰）；**`window_control`** 通过 Windows UI Automation + `PrintWindow` 静默读写/截屏被遮挡的后台窗口；物理 `desktop_input` 与剪贴板写入默认上锁防打扰 |
| **浏览器 Computer Use (1)** | `browser_control` | 默认 `mode="headless"` 完全静默无窗，并支持 **`mode="sandbox"`** 在隐藏桌面运行真 GPU Chrome；支持 **Set-of-Mark `[1][2][3]`**、20 步 `steps` 连招（含 `<select>` 下拉选择、2x Retina `dpr` 视口模拟）、自动捕获 JS 报错与 **`dom_audit`**、`screenshot(save_path)` 一键预览及 `close` 零残留关闭 |
| **派活与排障 (2)** | `dispatch_antigravity` `hub_logs` | 可选把大型工程异步派发给本机 CLI 代理后台执行；随时查询带 `req_id` 与耗时的结构化运行日志 |

---

## 像 Antigravity 一样实时观看与接管（3 种入口）

在 Gemini 网页版后台运行浏览器或隔离桌面时，无需切换前台，你可以随时打开统一实时监视器（`http://127.0.0.1:28791/live`，约 4–5 FPS MJPEG 推流，关闭即 0% CPU，支持**直接点击、滚轮、中文打字接管登录/验证码与一键急停**）：

1. **Chrome / Edge 原生侧边栏扩展（最像 Antigravity）**：在控制台「隔离桌面」页点 **「安装浏览器侧边栏扩展」**（程序自动释放内置扩展并打开目录），到 `chrome://extensions`（或 `edge://extensions`）开启开发者模式 → 加载已解压的扩展程序；在 `gemini.google.com` 按 **`Alt + G`** 即可在右侧滑出实时侧边栏！
2. **托盘一键弹出独立监视小窗（零扩展）**：右键右下角 Gemini娘托盘图标 → **「打开后台监视小窗」**。
3. **浏览器一键置顶画中画（Document PiP）**：在控制台「隔离桌面」页或 `/live` 页面点击 **「画中画」**，弹出始终置顶的悬浮小窗。

---

## 极速上手（3 步零命令行，普通人 2 分钟搞定）

> 全程**无需安装 Node.js / Go / Python**，无需手动编辑 `config.json`，也不用敲命令行！

### 第 1 步：点一下按钮，免费部署永久 Cloudflare 隧道
点击下方官方按钮，登录你的免费 Cloudflare 账号（**无需购买域名**），在页面里随便填一个自己记住的口令（`RELAY_ADMIN_TOKEN`）点部署即可：

<p>
  <a href="https://deploy.workers.cloudflare.com/?url=https://github.com/shamisen-dev/gemini-mcp-hub/tree/main/cf-worker" target="_blank">
    <img src="https://deploy.workers.cloudflare.com/button" alt="Deploy to Cloudflare" />
  </a>
</p>

部署完成后，记下你获得的永久网址（形如 `https://gemini-mcp-relay.你的名字.workers.dev`）和刚才填的口令。

### 第 2 步：下载程序，双击打开自动配置
1. 前往 [GitHub Releases](https://github.com/shamisen-dev/gemini-mcp-hub/releases) 下载 `gemini-mcp-hub-windows-amd64.exe`（放到你想长期存放的文件夹里，例如 `D:\Tools\gemini-mcp-hub\`）。
2. **直接双击运行**——它会自动藏进右下角系统托盘（无黑框），并自动在浏览器弹出 **Gemini娘新手向导**：
   - 把第 1 步的 **Cloudflare 网址** 和 **口令** 粘进去，点 **「保存并立即连接」**；
   - 在右侧顺手打开 **「开机静默自启」** 开关（以后重启电脑自动上线）；
   - 如需限定 Gemini 能访问的文件夹，切到「技能与目录」页面点几下鼠标增删即可。

### 第 3 步：粘贴 1 个链接进 Gemini
1. 在控制台右上角点 **「复制接入地址」**。
2. 打开 **Gemini 网页版 / 桌面端 → 设置 → 关联应用（Connectors）→ `+ 自定义`**，粘贴地址保存（OAuth 两项留空），并把工具权限设为 **「允许」**。
3. **重要使用提示**：在 Gemini 网页版新建对话时，务必先从「对话」切换到 **「任务」模式（Tasks）** 再 `@` 挂载你的本机连接器（普通对话模式不会加载自定义 MCP 工具）；推荐顺手新建纯英文技能（如 `local-dev-agent`）并粘贴 [docs/SKILL-PROMPT.md](./docs/SKILL-PROMPT.md) 中的指令。

<details>
<summary>开发者高级方式：命令行部署 Worker / 源码编译</summary>

#### 用 Wrangler CLI 部署 Cloudflare 隧道
```powershell
cd cf-worker
npx wrangler login
npx wrangler deploy
npx wrangler secret put RELAY_ADMIN_TOKEN
```

#### 从源码编译（需 Go 1.24+）
```powershell
go build -trimpath -ldflags="-s -w -H=windowsgui" -o gemini-mcp-hub.exe ./cmd/mcp-hub
```

#### 用脚本手动注册开机自启
```powershell
powershell -NoProfile -ExecutionPolicy Bypass -File .\scripts\install-autostart.ps1
```
</details>

---

## 安全设计

- **严格目录白名单**：默认拦截所有 `allowedRoots` 以外的路径、符号链接逃逸、UNC/设备前缀（`\\?\`）及 NTFS 备用数据流（`::$DATA`）。
- **敏感目录硬拦截 + 输出脱敏**：硬编码禁止读写 `.ssh`、`.aws`、`.gnupg`、浏览器凭证数据库及自身 `config.json`；内置 Secret Shield 自动脱敏常见 API Key、Token 与私钥。
- **控制台严格回环隔离**：`:28791` 仅监听 `127.0.0.1` 并校验 `Host`，绝不暴露到公网隧道；支持一键切换「只读守护」「禁止终端」和防误触「一键换锁」。

---

## 常用 CLI 命令

```powershell
.\gemini-mcp-hub.exe doctor   # 检查本机与 Cloudflare 远端连通性
.\gemini-mcp-hub.exe logs     # 查看最近 50 条运行日志
.\gemini-mcp-hub.exe version  # 查看版本号
```

## License

[MIT](./LICENSE)
