package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/stevessr/web-mcp/internal/runtime"
)

type consoleLanguage string

func (l consoleLanguage) text(zh, en string) string {
	switch strings.ToLower(strings.TrimSpace(string(l))) {
	case "en", "en-us", "en_us":
		return en
	default:
		return zh
	}
}

// Only translate application-owned statuses, never command arguments, URLs,
// executable names, approval JSON, or arbitrary error messages.
func (l consoleLanguage) shellStatus(status string) string {
	switch status {
	case "No retained shell":
		return l.text("没有保留的 Shell 会话", status)
	case "Retained shell busy":
		return l.text("保留的 Shell 正在运行命令", status)
	case "Retained shell closed":
		return l.text("保留的 Shell 已关闭", status)
	}
	if shell, left, ok := cutShellStatus(status); ok {
		return fmt.Sprintf(l.text("保留 %s 会话，空闲 %s 后关闭", "Retained %s shell; idle expiry in %s"), shell, left)
	}
	return status
}

func cutShellStatus(status string) (string, string, bool) {
	if !strings.HasPrefix(status, "Retained ") {
		return "", "", false
	}
	return strings.Cut(strings.TrimPrefix(status, "Retained "), " shell; idle expiry in ")
}

func (l consoleLanguage) tunnelStatus(status string) string {
	switch status {
	case "Starting":
		return l.text("正在连接隧道…", status)
	case "URL assigned":
		return l.text("临时公网地址已分配", status)
	case "Connected (verify configured route)":
		return l.text("命名隧道已连接，请确认公网路由可用", status)
	case "Stopped":
		return l.text("隧道未运行", status)
	}
	if detail, ok := strings.CutPrefix(status, "Exited: "); ok {
		return l.text("隧道已退出：", "Tunnel exited: ") + detail
	}
	return status
}

func (l consoleLanguage) diagnostics(report string) string {
	lines := strings.Split(report, "\n")
	for i, line := range lines {
		name, status, ok := strings.Cut(line, ": ")
		if !ok {
			continue
		}
		switch status {
		case "available":
			status = l.text("可用", status)
		case "not found on PATH":
			status = l.text("未在 PATH 中找到", status)
		case "embedded":
			status = l.text("已内置", status)
		}
		lines[i] = name + ": " + status
	}
	return strings.Join(lines, "\n")
}

func (l consoleLanguage) auditState(state string) string {
	switch state {
	case "pending":
		return l.text("待审核", state)
	case "approved":
		return l.text("已批准", state)
	case "denied":
		return l.text("已拒绝", state)
	case "running":
		return l.text("执行中", state)
	case "completed":
		return l.text("已完成", state)
	case "failed":
		return l.text("执行失败", state)
	case "nonzero exit":
		return l.text("非零退出码", state)
	case "execution timeout or cancelled":
		return l.text("执行超时或取消", state)
	case "approval expired or cancelled":
		return l.text("审批已过期或取消", state)
	case "cancelled before execution":
		return l.text("执行前已取消", state)
	default:
		return state
	}
}

func (l consoleLanguage) activity(events []runtime.AuditEvent) string {
	if len(events) == 0 {
		return l.text("暂无活动", "No activity recorded")
	}
	var out strings.Builder
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		id := e.ID
		if len(id) > 8 {
			id = id[:8]
		}
		fmt.Fprintf(&out, "%s  %s  %s  [%s]", e.At.Format("15:04:05"), e.Tool, l.auditState(e.State), id)
		if e.Duration > 0 {
			fmt.Fprintf(&out, "  %s", e.Duration.Round(time.Millisecond))
		}
		if i > 0 {
			out.WriteByte('\n')
		}
	}
	return out.String()
}

// Render only app-owned labels. Never put request arguments in the advice.
func (l consoleLanguage) advice(a runtime.Advice) string {
	switch a {
	case runtime.AdviceReadDisclosure:
		return l.text("数据外发：只读，但文件内容会返回 MCP 客户端。确认文件和接收方。", "Data disclosure: read-only, but the MCP client receives file contents. Verify the file and recipient.")
	case runtime.AdviceSensitivePath:
		return l.text("敏感路径：名称可能涉及凭据或配置。建议拒绝，除非确实需要并已核对。", "Sensitive path: the name may refer to credentials or configuration. Deny unless needed and verified.")
	case runtime.AdviceFileCreation:
		return l.text("写入：将在工作目录创建文件，不覆盖现有文件。确认路径和完整内容。", "Write: creates a file inside the workspace without overwriting. Verify the path and full contents.")
	case runtime.AdviceHostExecution:
		return l.text("高风险：以本机账号执行，工作目录不是沙盒。来源或效果不明确时建议拒绝。", "High risk: runs with the host account's permissions. The workspace is not a sandbox. Deny if origin or effects are unclear.")
	case runtime.AdviceRetainedShell:
		return l.text("高风险：复用 Shell，之前的目录、变量或函数可能改变本次命令的效果。", "High risk: reuses a shell. Earlier directories, variables or functions can change what this command does.")
	case runtime.AdviceEmbeddedCode:
		return l.text("代码执行：使用内置 MoeJS，不提供 Node API。仍需检查代码及其输出。", "Code execution: embedded MoeJS has no Node APIs. Still review the code and its output.")
	default:
		return l.text("未能分类：不能评估影响。建议先拒绝，再核对完整请求。", "Unclassified: effects are unknown. Deny until the full request can be verified.")
	}
}
