package browser

import (
	"context"
	"fmt"
)

// CloakPrepareProgress 描述 CloakBrowser Chromium 的后台准备阶段与实时进度。
type CloakPrepareProgress struct {
	Phase      string `json:"phase"`  // "idle" | "checking" | "downloading" | "verifying" | "extracting" | "activating" | "ready" | "failed"
	Source     string `json:"source"` // "mirror" | "official" | "upstream" | "cache" | ""
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"`
	Percent    int    `json:"percent"` // 0..100，未知时为 -1
	Message    string `json:"message,omitempty"`
}

// CloakPreparer 是宿主提供的 CloakBrowser Chromium 下载与缓存协调器。
//
// 非 nil 时，ensureCloakBinary 在第一次需要 CloakBrowser 时经它下载，并发的会话创建共用同一个进行中任务；
// 为 nil 时退回原有的 Node CloakbrowserEnsureBinary。
type CloakPreparer interface {
	// IsReady 报告宿主受管 CloakBrowser Chromium 是否已校验就绪，以及其可执行路径与缓存目录。
	IsReady() (binaryPath string, cacheDir string, ok bool)
	// Prepare 下载、校验并激活 CloakBrowser Chromium；并发调用应复用同一个进行中任务。
	Prepare(ctx context.Context, report func(CloakPrepareProgress)) error
}

func formatPreparingMessage(p CloakPrepareProgress) string {
	switch p.Phase {
	case "verifying":
		return "浏览器组件（CloakBrowser Chromium）正在校验文件完整性（100%），即将就绪；请稍候重试重新创建浏览器会话，不要换用其他浏览器。"
	case "extracting", "activating":
		return "浏览器组件（CloakBrowser Chromium）正在解压并激活受管组件（100%），即将就绪；请稍候重试重新创建浏览器会话，不要换用其他浏览器。"
	case "downloading":
		if p.Total > 0 && p.Percent >= 0 {
			dlMB := p.Downloaded / (1024 * 1024)
			totalMB := p.Total / (1024 * 1024)
			return fmt.Sprintf("浏览器组件（CloakBrowser Chromium）正在后台下载（已完成 %d%%，%d/%d MiB），下载会在后台继续，不会因这次调用结束而中断；请等待下载完成后重新创建浏览器会话，不要换用其他浏览器。", p.Percent, dlMB, totalMB)
		}
		if p.Percent >= 0 {
			return fmt.Sprintf("浏览器组件（CloakBrowser Chromium）正在后台下载（已完成 %d%%），下载会在后台继续，不会因这次调用结束而中断；请等待下载完成后重新创建浏览器会话，不要换用其他浏览器。", p.Percent)
		}
	case "checking":
		return "浏览器组件（CloakBrowser Chromium）正在检查受管缓存与下载源，准备会在后台继续；请稍候再重新创建浏览器会话，不要换用其他浏览器。"
	}
	return "浏览器组件（CloakBrowser Chromium）正在后台首次下载准备，下载会在后台继续，不会因这次调用结束而中断；请稍候片刻再重新创建浏览器会话，不要换用其他浏览器。"
}
