# Web MCP Diagnostics (ChatGPT plugin preview)

This directory is a plugin template, not an installed ChatGPT plugin. Its
reserved `.invalid` URL is deliberately nonfunctional. Do not replace it
with the desktop service URL on port 8765.

Run `go run -mod=readonly ./cmd/web-mcp-plugin-preview` from the repository
root. Use MCP Inspector with Streamable HTTP at `http://127.0.0.1:8766/mcp`.
The only tool, `web_mcp_connection_status`, reports whether the fixed local
desktop service port accepted a TCP connection. This does not establish that
the listener is Web MCP or that its authentication works. The tool doesn't
read files or access the desktop service token, approvals, or shell.
The preview listens on loopback and doesn't start a tunnel.

A ChatGPT workspace must support creating custom MCP servers. For private
testing, use a workspace's Secure MCP Tunnel if available, mapping only
port 8766; then register that separate diagnostics connection. The manifest's
placeholder is not needed when manually testing the connection. Don't publish
or expose port 8765, and don't add secrets to the manifest. The installed
ChatGPT/Dot connection is not tested by this repository preview.

[Package format](https://developers.openai.com/plugins/build/plugins) ·
[ChatGPT testing guide](https://developers.openai.com/plugins/deploy/connect-chatgpt)

CI builds and launches the preview as a standalone process, starts the real
Web MCP HTTP runtime on the same runner without the GUI, and checks the
three states over loopback: before startup, listening, and after shutdown.
No desktop tools are invoked and no public tunnel is opened.

## Download a tested preview

From the successful Actions run, download the `web-mcp-plugin-preview-OS-ARCH`
artifact for your platform. Extract the artifact and keep the inner ZIP as
the plugin template. Run the included `web-mcp-plugin-preview` executable
(`.exe` on Windows) to start the same local listener tested by CI. Existing
desktop app builds are uploaded separately.

The executable is a development artifact, not a signed installer. The inner
ZIP contains only the two manifests and this guide, not an executable or any
credentials. Its placeholder means ChatGPT cannot connect via the ZIP alone.
