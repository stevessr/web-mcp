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

Use **Connection → Check local MCP** (「连接 → 检查本机 MCP」) after starting the local service. It uses the built-in token to perform a real MCP handshake and list tools over loopback. It does not invoke tools or need a public tunnel. If it succeeds but your client cannot connect, check the client’s auth header, URL, and transport separately.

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
