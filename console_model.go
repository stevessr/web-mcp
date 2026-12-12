package main

import (
	"context"
	"errors"
	"time"

	"github.com/stevessr/web-mcp/internal/riskmodel"
)

type localReviewer interface {
	Probe(context.Context) error
	Review(context.Context, string) (bool, error)
	Close()
}

type modelResult struct {
	id   string
	warn bool
	err  error
}

const localModelDeadline = 8 * time.Second

func (c *console) configureModel() {
	if c.model != nil {
		return
	}
	t := c.lang.text
	m, err := riskmodel.FromEnvironment()
	if err != nil {
		c.modelSetupMessage.Set(c.lang.modelError(err))
		return
	}
	c.model = m
	c.modelConfigured.Set(true)
	c.modelSetupMessage.Set(t("可检查 Python 和固定权重，无须启动 MCP 服务。", "Check Python and the pinned model without starting the MCP service."))
}

func (l consoleLanguage) modelError(err error) string {
	t := l.text
	switch {
	case errors.Is(err, riskmodel.ErrNotConfigured):
		return t("未启用：请从设置了下列两个路径的终端启动应用。", "Not enabled. Start the app from a terminal with both variables below set.")
	case errors.Is(err, riskmodel.ErrPythonPath):
		return t("WEB_MCP_MODEL_PYTHON 未填写或不是绝对路径。更新后重新打开应用。", "WEB_MCP_MODEL_PYTHON is missing or is not absolute. Update it and restart the app.")
	case errors.Is(err, riskmodel.ErrModelDir):
		return t("WEB_MCP_MODEL_DIR 未填写或不是绝对路径。更新后重新打开应用。", "WEB_MCP_MODEL_DIR is missing or is not absolute. Update it and restart the app.")
	case errors.Is(err, context.DeadlineExceeded):
		return t("离线模型超时，可重试。", "Offline model timed out. Try again.")
	case errors.Is(err, riskmodel.ErrInterpreter):
		return t("Python 无法启动。检查 WEB_MCP_MODEL_PYTHON。", "Python could not start. Check WEB_MCP_MODEL_PYTHON.")
	case errors.Is(err, riskmodel.ErrDependencies):
		return t("Python 缺少依赖或依赖加载失败。按 README 在该虚拟环境内安装。", "Python could not load the required packages. Install them in that virtual environment as shown in the README.")
	case errors.Is(err, riskmodel.ErrAssetMissing):
		return t("找不到模型文件。检查 WEB_MCP_MODEL_DIR，或运行安装脚本。", "Model files are missing. Check WEB_MCP_MODEL_DIR or run the installer.")
	case errors.Is(err, riskmodel.ErrAssetInvalid):
		return t("模型文件不可读或校验不符。检查权限并重新运行安装脚本。", "Model files are unreadable or failed checksum verification. Check permissions and rerun the installer.")
	case errors.Is(err, riskmodel.ErrModelLoad):
		return t("文件校验通过，但模型没能加载。检查 ONNX Runtime 和平台兼容性。", "Files passed verification, but the model could not load. Check ONNX Runtime and platform compatibility.")
	case errors.Is(err, riskmodel.ErrInference):
		return t("模型没能完成这次复核，可重试。", "The model could not finish this review. Try again.")
	default:
		return t("模型进程没有正常响应，可重试。", "The model worker did not respond correctly. Try again.")
	}
}

func (c *console) clearModelSetup() {
	if c.modelSetupCancel != nil {
		c.modelSetupCancel()
		c.modelSetupCancel = nil
	}
	c.modelSetupDone = nil
	c.modelSetupBusy.Set(false)
}

func (c *console) checkModelSetup() {
	if c.model == nil || c.modelSetupBusy.Peek() || c.modelBusy.Peek() {
		return
	}
	t := c.lang.text
	ctx, cancel := context.WithTimeout(context.Background(), localModelDeadline)
	c.modelSetupCancel = cancel
	done := make(chan error, 1)
	c.modelSetupDone = done
	c.modelSetupBusy.Set(true)
	c.modelSetupMessage.Set(t("正在检查离线模型…", "Checking offline model…"))
	m := c.model
	go func() {
		defer cancel()
		done <- m.Probe(ctx)
	}()
}

func (c *console) refreshModelSetup() {
	select {
	case err := <-c.modelSetupDone:
		c.clearModelSetup()
		if err != nil {
			c.modelSetupMessage.Set(c.lang.modelError(err))
		} else {
			c.modelSetupMessage.Set(c.lang.text("离线模型就绪。未发送审批请求。", "Offline model is ready. No approval request was sent."))
		}
	default:
	}
}

func (c *console) clearModelReview() {
	if c.modelCancel != nil {
		c.modelCancel()
		c.modelCancel = nil
	}
	c.modelDone = nil
	c.modelBusy.Set(false)
	c.modelMessage.Set("")
}

func (c *console) reviewWithModel() {
	if c.model == nil || c.srv == nil || c.modelBusy.Peek() || c.modelSetupBusy.Peek() {
		return
	}
	review, ok := c.srv.Engine.Gate.PendingReview()
	if !ok || c.shown != review.ID {
		c.refresh()
		return
	}
	c.clearModelReview()
	t := c.lang.text
	ctx, cancel := context.WithTimeout(context.Background(), localModelDeadline)
	c.modelCancel = cancel
	done := make(chan modelResult, 1)
	c.modelDone = done
	c.modelBusy.Set(true)
	c.modelMessage.Set(t("正在本机复核…", "Checking locally…"))
	m := c.model
	go func() {
		defer cancel()
		warn, err := m.Review(ctx, review.Detail)
		done <- modelResult{id: review.ID, warn: warn, err: err}
	}()
}

func (c *console) refreshModel(id string) {
	select {
	case result := <-c.modelDone:
		c.clearModelReview()
		if id != result.id || id != c.shown {
			return
		}
		t := c.lang.text
		switch {
		case result.err != nil:
			c.modelMessage.Set(c.lang.modelError(result.err) + t(" 请继续按规则提示核对。", " Use the rule-based advice for this review."))
		case result.warn:
			c.modelMessage.Set(t("离线模型提示：参数里可能夹带影响审批的指令。", "Offline model warning: arguments may contain instructions intended to influence review."))
		default:
			c.modelMessage.Set(t("离线模型未提示；仍需核对完整请求。", "No model warning; still review the full request."))
		}
	default:
	}
}
