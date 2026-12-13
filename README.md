# Web-MCP

Go + MyGo native desktop console for using your own computer as an MCP execution environment.

**This is a supervised host runtime, not a virtual machine.** Start with a dedicated low-privilege account or an actual disposable VM. Commands run with that account's permissions; workspace confinement applies to direct file tools only. Never expose an unattended host with arbitrary command execution.

## Run

Requires Go 1.27.3+, MyGo platform prerequisites (GTK4 on Linux), and optional cloudflared, PowerShell 7, Bash, Fish, Node.js or Bun. MoeJS is embedded.

    go build -mod=readonly .
    go run -mod=readonly .

The desktop UI defaults to Simplified Chinese. Run `WEB_MCP_LANG=en go run -mod=readonly .` on Linux/macOS (or set `$env:WEB_MCP_LANG = "en"` in PowerShell before starting) to use English.

**中文快速开始：** 在「连接」选择专用工作目录并启动本机服务。复制 MCP 地址；需要令牌时勾选「显示令牌」。收到请求后进入「审批与活动」，先查看完整 JSON，再批准或拒绝。「设置」里可以选择 Shell、会话保留方式和空闲超时。只有主动启动 Cloudflare 隧道才会提供公网入口。

Start the local service from the desktop console, choose a dedicated workspace and copy the endpoint and newly generated bearer token. The tunnel is separately opt-in and may be stopped/restarted without stopping the local MCP service. The GUI polls connection state twice per second and displays the current public URL, or the local URL if the tunnel has exited. It also shows which optional runtimes are available on PATH. Leave the domain blank for a Quick Tunnel; for a named tunnel supply the HTTPS public origin, local cloudflared config path and tunnel name. Configure its ingress in Cloudflare to point to http://127.0.0.1:8765. Set the named tunnel originRequest.httpHostHeader to 127.0.0.1:8765 to preserve the SDK's localhost protection. Use Cloudflare Access for a named tunnel when available. The supplied domain does not provision DNS.

The MCP endpoint is /mcp. Use Streamable HTTP with an Authorization: Bearer header. Quick Tunnel does not support SSE, so this server uses stateless JSON responses. Clients must support custom HTTP headers; OAuth discovery is not implemented.

## Tools

| Tool | Arguments | Behavior |
| --- | --- | --- |
| sh | command, shell?, persistent? | Configurable default; explicit pwsh/bash/fish/sh; retained session requires local opt-in |
| exec | program, args? | Installed executable, argv without implicit shell |
| read | path | Relative regular file, bounded text output |
| write | path, content | Creates a new file exclusively; no overwrite yet |
| node | code, runtime? | node/bun/moejs; default moejs; embedded JS completion value |

## Saved connection settings

The workspace folder and named-tunnel fields are stored in the local user
configuration file. Successful service or tunnel starts remember the fields
they used. **Save connection settings** saves both without starting either.
Restarting restores the form only; the service and tunnel stay stopped. The
generated bearer token is never stored. Tool calls still need local approval.

## Shell preferences

Save the default shell and persistent mode in the local GUI. Defaults are pwsh on Windows and sh elsewhere, and persistence is off. Settings are stored in the user configuration directory, not in the repository, and apply when the local server next starts. The GUI displays the active configuration separately from saved preferences and shows whether the retained shell is absent, busy or approaching its idle expiry. Idle timeout can be configured locally. Invalid or oversized settings fall back to platform defaults with persistence off. A client may override the shell; when persistence is enabled locally, it may request a fresh process using persistent=false.

Persistent mode retains one shell process in memory (working directory, variables and functions), with combined stdout/stderr. The local Reset retained shell button destroys an idle retained process without stopping the server. Switching shell, a command timeout, a protocol error, a configurable 30–120 seconds of inactivity (default 120), or server shutdown destroys the retained session. It does not survive app restart and does not replay commands. It is intended for noninteractive commands; terminal input, background jobs and commands that replace/exit the shell are unsupported. Every command still requires separate approval. This is not a sandbox; child-process-tree cleanup is not yet guaranteed.

Every call queues an exact request for local approval. Click Review pending request, inspect the complete JSON and approve or deny once. Polling never silently binds the approval buttons to a new request. Approval expires after 45 seconds; execution is bounded to 30 seconds. Only one request is active at a time. The desktop console keeps a bounded in-memory activity history of the latest 64 state transitions, including pending, approved, denied, running and completed/failed states. It excludes command arguments, file contents, outputs and tokens. The operator may clear it locally; no audit history is exported via MCP or stored on disk. Outputs are limited to 64 KiB per stream. The approval JSON is limited to 4 KiB. MoeJS runs without Node APIs, with a 32 MiB JS allocation budget. Node/Bun use installed executables.

The service listens only on loopback, authenticates every request, rejects browser origins, and stops/revokes its ephemeral token on local shutdown. Stopping the server cancels active requests; child-process trees may survive on some OSes and need stronger OS-specific containment before production. Do not run as administrator/root. No credentials should be stored in the repository.

## Development

MVP: native desktop control, five typed tools, JSON transport, temporary/named tunnel lifecycle. CI builds and uploads platform binaries for development testing. These are not installers and may require native desktop dependencies. Next: real desktop and tunnel tests, OS job/process-group isolation, safe editing, binary file transfer and installers. No OAuth yet.

References: https://mygo.run/docs ; https://github.com/modelcontextprotocol/go-sdk ; https://developers.cloudflare.com/tunnel/ ; https://github.com/MoeForge/moejs

### Local approval advisor

The approval tab shows a built-in, offline rules model beside the exact request.
It flags potential credentials by path name, file disclosure or creation,
execution with host-account privileges, retained shell state, and embedded JS
separately. An unrecognized request is labeled unclassified. The advisor does
not execute or parse commands as shell syntax, read the target file, call an
external model, send advice to MCP clients, or store request parameters. A
normal-looking path can still contain secrets; the hints are not a security
gate. Local approval or denial is still required on every request.

### Optional offline model warning

The desktop can additionally run a **manual** injection-warning pass with the
pinned Bastion xsmall CPU INT8 model (~87 MB of weights plus ~9 MB tokenizer).
The model is not bundled. Downloading it is optional; review its [model license
and card](https://huggingface.co/bastionsoft/binary-bastion-prompt-protection-deberta-v3-xsmall-v1/tree/3a5bbe0e8eadf86213378e4806da42a1a3177df8)
before installing. No server, tunnel, model download, or inference is started
by enabling the option. Weights and tokenizer are both checked by SHA-256.
Use a trusted virtual environment outside the shared MCP workspace.
Use Python 3.11 or 3.12 with a platform that has the listed CPU wheels.

For Linux/macOS (same commands in Bash and Fish):

    python3 -m venv ~/.local/share/web-mcp/model-venv
    ~/.local/share/web-mcp/model-venv/bin/python -m pip install onnxruntime==1.24.2 tokenizers==0.22.2
    python3 scripts/install-risk-model.py ~/.local/share/web-mcp/model
    env WEB_MCP_MODEL_PYTHON="$HOME/.local/share/web-mcp/model-venv/bin/python" WEB_MCP_MODEL_DIR="$HOME/.local/share/web-mcp/model" go run -mod=readonly .

On Windows PowerShell:

    $base = Join-Path $env:LOCALAPPDATA "web-mcp"
    py -3 -m venv (Join-Path $base "model-venv")
    $env:WEB_MCP_MODEL_PYTHON = Join-Path $base "model-venv\Scripts\python.exe"
    & $env:WEB_MCP_MODEL_PYTHON -m pip install onnxruntime==1.24.2 tokenizers==0.22.2
    $env:WEB_MCP_MODEL_DIR = Join-Path $base "model"
    & $env:WEB_MCP_MODEL_PYTHON scripts/install-risk-model.py $env:WEB_MCP_MODEL_DIR
    go run -mod=readonly .

Use **Settings → Offline model → Check offline model setup** (「设置 →
离线模型 → 检查离线模型安装」) to check the configured Python, dependencies
and pinned assets before starting MCP. The check only sends a local health ping.
It does not run a review, download files, launch a tunnel, or turn on MCP.

In **Approvals & activity** (「审批与活动」), first review the full request,
then click **Check with offline model** (「用离线模型复核」). Short requests
take one pass; longer ones use overlapping token windows instead of silently
dropping the remainder. Only this manually reviewed request goes to the
local stdio worker, with an eight-second deadline. A result does not change
the rule advice or enable approval, and an older result is discarded when
the request ends. The warning is not stored, sent to MCP clients, or uploaded.
“No model warning” does not mean safe. Every tool still requires local approval.

The model assets are never added to the application binary. On the small
workbench pilot the packed JSON format performed better than the same request
in display formatting. That pilot is not a safety guarantee: both the
public test split and long synthetic inputs still contain missed cases.

If Python cannot launch, verify the interpreter path. If dependencies cannot
load, install them in that interpreter's virtual environment. If files are
missing or do not pass verification, rerun the installer. A timed-out or
broken model process is closed; click again to retry. Rule-based guidance
and human approval remain available throughout.

## Web console: exclusive VNC and retained terminals

The web console is a separate **opt-in loopback listener**, not another route on the MCP server. The MCP tunnel and MCP tool review still work as before. Browser sign-in uses the exact current MCP access token from the desktop console; it rotates when the local service restarts. The browser keeps it only in memory, never in a URL, cookie or local storage. A WebSocket needs a fresh backend-issued 30-second, one-use grant bound to the exact origin, host and endpoint. Reconnecting to a terminal requires a new grant, not a new shell.

**桌面端启用（无需环境变量）：** 启动 MCP 本机服务，然后在「连接 → 网页控制台」填写端口与可选的本机 VNC 地址，点「启用网页控制台」。保存参数只保存端口、VNC 地址和模式，不会自动启动控制台或隧道。点「关闭网页控制台和终端」会关闭网页连接及其托管终端，MCP、原有隧道和审批保持运行。再次启用须为每个连接领取新的一次性凭证；MCP 令牌本身不轮换，除非停止整个本机服务。

The web terminal starts in the selected workspace and runs with your OS user privileges. The workspace is **not an OS sandbox**. Only give the shared access token to an operator authorized to control the machine.

Process-only configuration remains available for an intentional launch setup:

```sh
# Linux/macOS: web terminals, plus VNC if a local VNC server is already running.
env WEB_MCP_CONSOLE=1 WEB_MCP_CONSOLE_VNC_TARGET=127.0.0.1:5900 go run -mod=readonly .
```

- Browse to [http://127.0.0.1:8766/console/](http://127.0.0.1:8766/console/) and paste the current MCP token. Omit the VNC target for terminals only. Change the loopback port in the desktop form or with `WEB_MCP_CONSOLE_PORT` when using process-only configuration.
- **VNC:** the target is an operator-configured numeric loopback address running RFB. Web-MCP does not install, start or configure a VNC server. One Web-MCP viewer at a time; a second connection is rejected without displacing the first. Existing VNC clients outside Web-MCP are not kicked out. If the local VNC server requests a separate VNC password, enter it in the browser viewer; it is not the Web-MCP password and is sent only over the RFB connection. A locked or headless desktop still depends on your chosen VNC server and compositor.
- **Terminals:** all Web-MCP browser terminals are listed and shown as separate live panes. Browser disconnects retain the shell and up to 128 KiB of output in memory. There are up to eight terminals, up to eight connections per terminal, and only one writer per terminal at a time. If a browser vanishes without closing its socket, missed keepalives release the writer without killing the shell. A terminal expires after 30 minutes with no viewer or after eight hours total. Ending the terminal or stopping the service closes its PTY and managed shell; this is not a guarantee that self-daemonized children are contained. Existing MCP tool calls and their separate retained shell are not connected to these panes. The PTY backend is available on Linux/macOS. On Windows, set `WEB_MCP_CONSOLE_TERMINAL=0` to enable VNC alone, with the VNC target set.
- **Remote access:** the existing MCP tunnel does not expose this separate listener. Prefer a private network or an authenticated HTTPS reverse proxy. Only if explicitly exposing the web console, configure your separate trusted proxy to forward to the console port, including WebSocket upgrades. Preserve the same Host (and port) for both the grant request and WebSocket upgrade, and set `WEB_MCP_CONSOLE_ORIGIN` to the exact HTTPS origin (e.g. `https://console.example.com`, no trailing slash); use an additional access gate and avoid logging authorization or WebSocket protocol headers. Nothing in Web-MCP provisions this route or deploys it. Unlike MCP, entering a command in an already authenticated interactive terminal does not open an MCP review prompt.

The viewer and terminal renderer use locally bundled noVNC, xterm.js 5.5.0 and xterm-addon-fit 0.10.0. Their notices are shipped with the sources. No third-party CDN is required when using the console.
