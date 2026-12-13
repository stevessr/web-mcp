package main

import (
	"context"
	"fmt"
	"runtime"
	"strconv"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/stevessr/web-mcp/internal/diagnostics"
	"github.com/stevessr/web-mcp/internal/server"
	"github.com/stevessr/web-mcp/internal/settings"
	"github.com/stevessr/web-mcp/internal/tunnel"
)

type console struct {
	lang                       consoleLanguage
	prefs                      settings.Settings
	srv                        *server.Server
	tun                        *tunnel.Tunnel
	shown                      string
	pickWorkspace              func()
	writeSettings              func(settings.Settings) error
	model                      localReviewer
	modelCancel                context.CancelFunc
	modelDone                  <-chan modelResult
	modelSetupCancel           context.CancelFunc
	modelSetupDone             <-chan error
	modelSetupMessage          *ui.Signal[string]
	modelSetupBusy             *ui.Signal[bool]
	modelMessage               *ui.Signal[string]
	modelBusy, modelConfigured *ui.Signal[bool]

	dir, domain, config, tunnelName                                    *ui.Signal[string]
	status, publicStatus, address, webAddress, token, connectionStatus *ui.Signal[string]
	webPort, webTarget, webStatus                                      *ui.Signal[string]
	webTerminal, webRunning                                            *ui.Signal[bool]
	request, advice, pending, activity                                 *ui.Signal[string]
	shell, idle, activeShell, shellStatus, prefStatus, runtimes        *ui.Signal[string]
	running, tunnelRunning, waiting, reviewed, showToken, persistent   *ui.Signal[bool]
}

func newConsole(lang consoleLanguage, prefs settings.Settings, loadErr error) *console {
	t := lang.text
	signal := ui.NewSignal[string]
	prefStatus := t("保存后，下次启动本机服务时生效。", "Saved settings apply on the next local start.")
	if loadErr != nil {
		prefStatus = t("读取设置失败：", "Could not load settings: ") + loadErr.Error()
	}
	return &console{
		lang: lang, prefs: prefs, writeSettings: settings.Save,
		modelMessage: signal(""), modelBusy: ui.NewSignal(false), modelConfigured: ui.NewSignal(false),
		modelSetupMessage: signal(""), modelSetupBusy: ui.NewSignal(false),
		dir: signal(prefs.Workspace), domain: signal(prefs.TunnelDomain),
		config: signal(prefs.TunnelConfig), tunnelName: signal(prefs.TunnelName),
		connectionStatus: signal(""),
		status:           signal(t("本机服务未启动", "Local service stopped")),
		publicStatus:     signal(lang.tunnelStatus("Stopped")), address: signal(""), webAddress: signal(""), token: signal(""),
		webPort: signal(strconv.Itoa(prefs.WebConsolePort())), webTarget: signal(prefs.WebVNCTarget),
		webStatus: signal(t("未启用", "Disabled")), webRunning: ui.NewSignal(false),
		webTerminal: ui.NewSignal(runtime.GOOS != "windows" && !prefs.WebVNCOnly),
		request:     signal(""), advice: signal(""), pending: signal(t("暂无待审批请求", "No pending request")),
		activity: signal(lang.activity(nil)), shell: signal(prefs.Shell),
		idle:        signal(strconv.Itoa(int(prefs.IdleTimeout().Seconds()))),
		activeShell: signal(t("无运行中的 Shell 配置", "No active shell configuration")),
		shellStatus: signal(lang.shellStatus("No retained shell")), prefStatus: signal(prefStatus),
		runtimes: signal(lang.diagnostics(diagnostics.Report())),
		running:  ui.NewSignal(false), tunnelRunning: ui.NewSignal(false), waiting: ui.NewSignal(false),
		reviewed: ui.NewSignal(false), showToken: ui.NewSignal(false), persistent: ui.NewSignal(prefs.Persistent),
	}
}

func (c *console) close() {
	c.clearModelReview()
	c.clearModelSetup()
	if c.model != nil {
		c.model.Close()
		c.model = nil
	}
	c.modelConfigured.Set(false)
	if c.tun != nil {
		c.tun.Stop()
		c.tun = nil
	}
	if c.srv != nil {
		c.srv.Stop()
		c.srv = nil
	}
}

func (c *console) refresh() {
	c.refreshModelSetup()
	if c.srv == nil {
		return
	}
	t := c.lang.text
	c.activity.Set(c.lang.activity(c.srv.Engine.Gate.History()))
	c.shellStatus.Set(c.lang.shellStatus(c.srv.Engine.ShellStatus()))
	id, detail := c.srv.Engine.Gate.Snapshot()
	if c.shown != "" && c.shown != id {
		// Never rebind approval buttons to a different request during polling.
		c.shown = ""
		c.clearModelReview()
		c.reviewed.Set(false)
		c.advice.Set("")
		c.request.Set(t("已查看的请求已结束或过期，请重新查看。", "The reviewed request ended or expired. Review again."))
	}
	c.refreshModel(id)
	c.waiting.Set(id != "")
	switch {
	case id != "":
		c.pending.Set(t("有请求等待本机审批", "Request waiting for local approval"))
	case detail == "Request decided; waiting for completion":
		c.pending.Set(t("已处理审批，等待请求结束", "Request decided; waiting for completion"))
	default:
		c.pending.Set(t("暂无待审批请求", "No pending request"))
	}
	if c.tun != nil {
		addr, state := c.tun.Status()
		if addr == "" {
			addr = c.srv.URL
		}
		c.address.Set(addr)
		c.publicStatus.Set(c.lang.tunnelStatus(state))
		if !c.tun.Running() {
			c.tun = nil
			c.tunnelRunning.Set(false)
		}
	}
}

func (c *console) rememberConnection(workspace, tunnelFields bool) {
	t := c.lang.text
	next := c.prefs
	if workspace {
		next.Workspace = strings.TrimSpace(c.dir.Peek())
	}
	if tunnelFields {
		next.TunnelDomain = strings.TrimSpace(c.domain.Peek())
		next.TunnelConfig = strings.TrimSpace(c.config.Peek())
		next.TunnelName = strings.TrimSpace(c.tunnelName.Peek())
	}
	if next == c.prefs {
		return
	}
	if err := c.writeSettings(next); err != nil {
		c.connectionStatus.Set(t("连接设置未保存：", "Connection settings not saved: ") + err.Error())
		return
	}
	c.prefs = next
	c.connectionStatus.Set(t("已保存在本机，下次启动会自动填入。", "Saved locally and restored next time."))
}

func (c *console) startLocal() {
	t := c.lang.text
	if c.srv != nil {
		return
	}
	dir := strings.TrimSpace(c.dir.Peek())
	if dir == "" {
		c.status.Set(t("请先选择工作目录", "Choose a workspace first"))
		return
	}
	srv, err := server.StartWithSettings(dir, c.prefs)
	if err != nil {
		c.status.Set(t("启动本机服务失败：", "Could not start local service: ") + err.Error())
		return
	}
	c.srv = srv
	c.configureModel()
	c.rememberConnection(true, false)
	c.running.Set(true)
	c.address.Set(srv.URL)
	c.webAddress.Set(srv.WebConsoleURL())
	c.webRunning.Set(srv.WebConsoleURL() != "")
	if c.webRunning.Get() {
		c.webStatus.Set(t("已从启动参数启用", "Enabled by process configuration"))
	}
	c.token.Set(srv.Token)
	c.showToken.Set(false)
	c.activity.Set(c.lang.activity(nil))
	c.status.Set(t("本机服务运行中", "Local service running"))
	mode := t("每次新建进程", "fresh process")
	if c.prefs.Persistent {
		mode = t("保留会话", "retained session")
	}
	c.activeShell.Set(fmt.Sprintf(t("当前 Shell：%s（%s）", "Active shell: %s (%s)"), c.prefs.Shell, mode))
}

func (c *console) stopAll() {
	t := c.lang.text
	previous := c.srv
	c.close()
	c.configureModel()
	if previous != nil {
		c.activity.Set(c.lang.activity(previous.Engine.Gate.History()))
	}
	c.running.Set(false)
	c.tunnelRunning.Set(false)
	c.waiting.Set(false)
	c.reviewed.Set(false)
	c.advice.Set("")
	c.shown = ""
	c.address.Set("")
	c.webAddress.Set("")
	c.webRunning.Set(false)
	c.webStatus.Set(t("未启用", "Disabled"))
	c.token.Set("")
	c.showToken.Set(false)
	c.request.Set("")
	c.pending.Set(t("暂无待审批请求", "No pending request"))
	c.status.Set(t("本机服务已停止，旧令牌已作废", "Local service stopped and old token revoked"))
	c.publicStatus.Set(c.lang.tunnelStatus("Stopped"))
	c.activeShell.Set(t("无运行中的 Shell 配置", "No active shell configuration"))
	c.shellStatus.Set(c.lang.shellStatus("No retained shell"))
}

func (c *console) webOptions() (server.WebOptions, error) {
	port, err := strconv.Atoi(strings.TrimSpace(c.webPort.Peek()))
	if err != nil {
		return server.WebOptions{}, fmt.Errorf("%s", c.lang.text("端口必须为数字", "Port must be a number"))
	}
	opts := server.WebOptions{Port: port, VNCTarget: strings.TrimSpace(c.webTarget.Peek()), Terminal: runtime.GOOS != "windows" && c.webTerminal.Peek()}
	if err := settings.ValidateWebOptions(opts.Port, opts.VNCTarget); err != nil {
		return server.WebOptions{}, err
	}
	if !opts.Terminal && opts.VNCTarget == "" {
		return server.WebOptions{}, fmt.Errorf("%s", c.lang.text("请选择网页终端或填写本机 VNC 地址", "Enable web terminals or enter a local VNC target"))
	}
	return opts, nil
}

func (c *console) saveWebOptions() {
	t := c.lang.text
	opts, err := c.webOptions()
	if err != nil {
		c.webStatus.Set(err.Error())
		return
	}
	next := c.prefs
	next.WebPort, next.WebVNCTarget, next.WebVNCOnly = opts.Port, opts.VNCTarget, !opts.Terminal
	if err := c.writeSettings(next); err != nil {
		c.webStatus.Set(t("设置未保存：", "Settings not saved: ") + err.Error())
		return
	}
	c.prefs = next
	c.webStatus.Set(t("已保存参数。不会自动启用。", "Options saved. The web console will not start automatically."))
}

func (c *console) startWeb() {
	t := c.lang.text
	if c.srv == nil || c.webRunning.Get() {
		return
	}
	opts, err := c.webOptions()
	if err != nil {
		c.webStatus.Set(err.Error())
		return
	}
	address, err := c.srv.StartWebConsole(opts)
	if err != nil {
		c.webStatus.Set(t("网页控制台未启动：", "Web console not started: ") + err.Error())
		return
	}
	c.webAddress.Set(address)
	c.webRunning.Set(true)
	c.webStatus.Set(t("网页控制台正在监听本机地址。", "The web console is listening on loopback."))
}

func (c *console) stopWeb() {
	if c.srv == nil || !c.webRunning.Get() {
		return
	}
	c.srv.StopWebConsole()
	c.webAddress.Set("")
	c.webRunning.Set(false)
	c.webStatus.Set(c.lang.text("网页连接和终端已关闭；MCP 仍在运行。", "Browser connections and terminals closed; MCP is still running."))
}

func (c *console) savePrefs() {
	t := c.lang.text
	seconds, err := strconv.Atoi(strings.TrimSpace(c.idle.Peek()))
	if err != nil || seconds < 30 || seconds > 120 {
		c.prefStatus.Set(t("空闲超时须为 30–120 秒。", "Idle timeout must be 30–120 seconds."))
		return
	}
	prefs := c.prefs
	prefs.Shell = c.shell.Peek()
	prefs.Persistent = c.persistent.Peek()
	prefs.IdleSeconds = seconds
	if err := c.writeSettings(prefs); err != nil {
		c.prefStatus.Set(t("保存设置失败：", "Could not save settings: ") + err.Error())
		return
	}
	c.prefs = prefs
	c.prefStatus.Set(t("设置已保存，下次启动本机服务时生效。", "Settings saved. They apply on the next local start."))
}

func (c *console) startTunnel() {
	if c.srv == nil || (c.tun != nil && c.tun.Running()) {
		return
	}
	tun, err := tunnel.Start(strings.TrimSpace(c.domain.Peek()), strings.TrimSpace(c.config.Peek()), strings.TrimSpace(c.tunnelName.Peek()))
	if err != nil {
		c.publicStatus.Set(c.lang.text("启动隧道失败：", "Could not start tunnel: ") + err.Error())
		return
	}
	c.tun = tun
	c.rememberConnection(false, true)
	c.tunnelRunning.Set(true)
	c.refresh()
}

func (c *console) stopTunnel() {
	if c.tun != nil {
		c.tun.Stop()
		c.tun = nil
	}
	c.tunnelRunning.Set(false)
	c.publicStatus.Set(c.lang.tunnelStatus("Stopped"))
	if c.srv != nil {
		c.address.Set(c.srv.URL)
	}
}

func (c *console) review() {
	if c.srv == nil {
		return
	}
	review, ok := c.srv.Engine.Gate.PendingReview()
	if review.ID != c.shown {
		c.clearModelReview()
	}
	c.shown = review.ID
	c.reviewed.Set(ok)
	if !ok {
		c.advice.Set("")
		c.request.Set("")
		c.refresh()
		return
	}
	c.request.Set(review.Detail) // exact tool and JSON, no translations or truncation
	c.advice.Set(c.lang.advice(review.Advice))
}

func (c *console) decide(allow bool) {
	if c.srv == nil || c.shown == "" {
		return
	}
	t := c.lang.text
	ok := c.srv.Engine.Gate.Decide(c.shown, allow)
	c.clearModelReview()
	c.shown = ""
	c.reviewed.Set(false)
	c.advice.Set("")
	switch {
	case !ok:
		c.request.Set(t("该请求已失效，请重新查看。", "The request is no longer active. Review again."))
	case allow:
		c.request.Set(t("已批准当前请求一次。", "Approved this request once."))
	default:
		c.request.Set(t("已拒绝当前请求。", "Denied this request."))
	}
	c.refresh()
}

func section(title string, body func()) {
	ui.Column().Style(s.Width(s.Fill), s.Padding(16), s.Gap(9),
		s.Background(s.Palette.Surface), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(10)).Children(func() {
		ui.Text(title).Style(s.FontSize(17))
		body()
	})
}

func hint(text string) {
	ui.Text(text).Style(s.Width(s.Fill), s.TextColor(s.Palette.TextMuted))
}

func field(label string, value *ui.Signal[string], placeholder string) {
	ui.Text(label)
	ui.TextInput(value).Placeholder(placeholder).Style(s.Width(s.Fill))
}

func (c *console) render() {
	t := c.lang.text
	tab := ui.NewSignal(0)
	ui.Column().Style(s.Width(s.Fill), s.Height(s.Fill), s.Gap(10), s.Padding(16)).Children(func() {
		ui.Text(t("Web-MCP 本机控制台", "Web-MCP Local Console")).Style(s.FontSize(24))
		ui.Row().Style(s.Gap(14), s.Wrap(true)).Children(func() {
			ui.Text(c.status)
			ui.Button(c.pending).OnClick(func() { tab.Set(1) })
		})
		ui.Tabs(tab, t("连接", "Connection"), t("审批与活动", "Approvals & activity"), t("设置", "Settings"))
		ui.TabPanels(tab, func() { c.panel(c.connection) }, func() { c.panel(c.approvals) }, func() { c.panel(c.settings) })
	})
}

func (c *console) panel(contents func()) {
	ui.ScrollView().Style(s.Width(s.Fill), s.Grow(1), s.MinHeight(0)).Children(func() {
		ui.Column().Style(s.Width(s.Fill), s.Gap(12)).Children(contents)
	})
}

func (c *console) connection() {
	t := c.lang.text
	section(t("本机服务", "Local service"), func() {
		hint(t("请选择专用工作目录。每次工具调用都要在本机确认。", "Use a dedicated workspace. Every tool call requires local approval."))
		field(t("工作目录", "Workspace folder"), c.dir, t("工作目录的绝对路径", "Absolute folder path"))
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			if c.pickWorkspace != nil {
				ui.Button(t("选择目录…", "Choose folder…")).OnClick(c.pickWorkspace)
			}
			ui.PrimaryButton(t("启动本机服务", "Start local service")).Disabled(c.running).OnClick(c.startLocal)
			ui.Button(t("全部停止并作废令牌", "Stop all and revoke token")).Disabled(func() bool { return !c.running.Get() }).OnClick(c.stopAll)
		})
		ui.Text(t("MCP 地址", "MCP endpoint"))
		ui.TextInput(c.address).ReadOnly(true).Style(s.Width(s.Fill))
		ui.Text(t("访问令牌（重启后更换）", "Access token (rotates on restart)"))
		ui.TextInput(c.token).ReadOnly(true).Password(func() bool { return !c.showToken.Get() }).Style(s.Width(s.Fill))
		ui.Checkbox(c.showToken, t("显示令牌", "Show token")).Disabled(func() bool { return !c.running.Get() })
	})
	section(t("网页控制台 · 本机独立开关", "Web console · Local control"), func() {
		hint(t("与 MCP 共用令牌。网页终端可用当前系统用户权限执行命令；会话不经 MCP 审批。", "Uses the MCP token. Interactive terminals run with your OS user privileges and do not go through MCP approval."))
		field(t("网页端口", "Web port"), c.webPort, "8766")
		field(t("本机 VNC 地址（可留空）", "Local VNC target (optional)"), c.webTarget, "127.0.0.1:5900")
		if runtime.GOOS != "windows" {
			ui.Checkbox(c.webTerminal, t("允许网页持久终端", "Allow retained web terminals"))
		} else {
			hint(t("Windows 目前仅支持网页 VNC。", "On Windows only web VNC is available."))
		}
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Button(t("保存参数", "Save options")).Disabled(c.webRunning).OnClick(c.saveWebOptions)
			ui.PrimaryButton(t("启用网页控制台", "Enable web console")).Disabled(func() bool { return !c.running.Get() || c.webRunning.Get() }).OnClick(c.startWeb)
			ui.Button(t("关闭网页控制台和终端", "Stop web console and terminals")).Disabled(func() bool { return !c.webRunning.Get() }).OnClick(c.stopWeb)
		})
		ui.Text(t("网页控制台地址", "Web console URL"))
		ui.TextInput(c.webAddress).ReadOnly(true).Style(s.Width(s.Fill))
		ui.Text(c.webStatus).Style(s.Width(s.Fill))
	})
	section(t("Cloudflare 隧道 · 可选", "Cloudflare Tunnel · Optional"), func() {
		hint(t("默认只监听本机。开启隧道会提供公网入口；请保管令牌。", "The service is local by default. A tunnel exposes a public endpoint; keep the token private."))
		field(t("公网域名（留空使用临时隧道）", "Public origin (blank for a temporary tunnel)"), c.domain, "https://mcp.example.com")
		field(t("命名隧道配置文件", "Named tunnel config file"), c.config, t("本地配置文件路径", "Local config file path"))
		field(t("命名隧道名称或 UUID", "Named tunnel name or UUID"), c.tunnelName, "")
		ui.Button(t("保存连接设置", "Save connection settings")).OnClick(func() { c.rememberConnection(true, true) })
		ui.Text(c.connectionStatus).Style(s.Width(s.Fill))
		ui.Text(c.publicStatus).Style(s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			ui.Button(t("启动隧道", "Start tunnel")).Disabled(func() bool { return !c.running.Get() || c.tunnelRunning.Get() }).OnClick(c.startTunnel)
			ui.Button(t("仅停止隧道", "Stop tunnel only")).Disabled(func() bool { return !c.tunnelRunning.Get() }).OnClick(c.stopTunnel)
		})
	})
}

func (c *console) approvals() {
	t := c.lang.text
	section(t("待审批请求", "Requests awaiting approval"), func() {
		ui.Text(c.pending)
		hint(t("分类仅供参考，不会自动批准。请查看完整请求；批准仅对当前这条生效。", "The local classification is advisory, never automatic approval. Review the full request; approval applies only to that request."))
		ui.Button(t("查看待审批请求", "Review pending request")).Disabled(func() bool { return !c.waiting.Get() }).OnClick(c.review)
		ui.Text(c.advice).Style(s.Width(s.Fill))
		ui.Button(t("用离线模型复核", "Check with offline model")).Disabled(func() bool {
			return !c.modelConfigured.Get() || !c.reviewed.Get() || c.modelBusy.Get() || c.modelSetupBusy.Get()
		}).OnClick(c.reviewWithModel)
		ui.Text(c.modelMessage).Style(s.Width(s.Fill))
		ui.TextArea(c.request).ReadOnly(true).Lines(5, 11).Style(s.Width(s.Fill))
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			ui.PrimaryButton(t("批准当前请求一次", "Approve reviewed request once")).Disabled(func() bool { return !c.reviewed.Get() }).OnClick(func() { c.decide(true) })
			ui.Button(t("拒绝当前请求", "Deny reviewed request")).Disabled(func() bool { return !c.reviewed.Get() }).OnClick(func() { c.decide(false) })
		})
	})
	section(t("本机活动记录", "Local activity"), func() {
		hint(t("仅记录工具名、状态与耗时，不保存参数、输出或令牌。", "Records tool names, states and timings, not arguments, output or tokens."))
		ui.TextArea(c.activity).ReadOnly(true).Lines(4, 8).Style(s.Width(s.Fill))
		ui.Button(t("清空活动", "Clear activity")).OnClick(func() {
			if c.srv != nil {
				c.srv.Engine.Gate.ClearHistory()
			}
			c.activity.Set(c.lang.activity(nil))
		})
	})
}

func (c *console) settings() {
	t := c.lang.text
	section(t("Shell 设置", "Shell settings"), func() {
		ui.Text(t("默认 Shell", "Default shell"))
		ui.Select(c.shell, []string{"pwsh", "sh", "bash", "fish"})
		ui.Toggle(c.persistent, t("保留已批准的 Shell 会话", "Retain an approved shell session"))
		field(t("会话空闲超时（秒）", "Session idle timeout (seconds)"), c.idle, "30–120")
		ui.Row().Style(s.Gap(8), s.Wrap(true)).Children(func() {
			ui.PrimaryButton(t("保存设置", "Save settings")).OnClick(c.savePrefs)
			ui.Button(t("清除保留会话", "Reset retained session")).Disabled(func() bool { return !c.running.Get() }).OnClick(func() {
				if c.srv == nil {
					return
				}
				if c.srv.Engine.ResetShell() {
					c.prefStatus.Set(t("已清除保留会话。", "Retained session cleared."))
				} else {
					c.prefStatus.Set(t("Shell 正在使用；如需取消，请停止服务。", "Shell busy; stop the service to cancel."))
				}
				c.refresh()
			})
		})
		ui.Text(c.prefStatus).Style(s.Width(s.Fill))
		ui.Text(c.activeShell).Style(s.Width(s.Fill))
		ui.Text(c.shellStatus).Style(s.Width(s.Fill))
	})
	section(t("离线模型", "Offline model"), func() {
		ui.Text(c.modelSetupMessage).Style(s.Width(s.Fill))
		ui.Button(t("检查离线模型安装", "Check offline model setup")).Disabled(func() bool {
			return !c.modelConfigured.Get() || c.modelSetupBusy.Get() || c.modelBusy.Get()
		}).OnClick(c.checkModelSetup)
	})
	section(t("运行环境", "Runtime availability"), func() {
		ui.Text(c.runtimes).Style(s.Width(s.Fill))
		ui.Button(t("重新检查", "Check again")).OnClick(func() { c.runtimes.Set(c.lang.diagnostics(diagnostics.Report())) })
	})
}
