package httpapi

import (
	"net/http"
	"strings"
	"time"

	"elainachat/server/internal/updatecheck"
)

// updateResponse 让 /api/app/update 既有检测结果，又带上当前版本与发行形态：
// 前端据此给出对应安装包的下载入口。
type updateResponse struct {
	updatecheck.Result
	Current string `json:"current"`
	Edition string `json:"edition"`
	// Summary 是页面直接渲染的形状：hasUpdate 与按平台分好的下载项都在这里算，
	// 前端不再各持一份版本比较与资产分类（APK 也有内嵌服务，两端走同一条路）。
	Summary *updatecheck.Summary `json:"summary,omitempty"`
}

// handleAppUpdate 只做检测与提示，不做自我更新。
func (s *Server) handleAppUpdate(w http.ResponseWriter, r *http.Request) {
	custom := strings.TrimSpace(r.URL.Query().Get("source"))
	var result updatecheck.Result
	if custom != "" {
		release, err := updatecheck.FetchCustomSource(r.Context(), custom, 0)
		if err != nil {
			result = updatecheck.Result{
				OK:        false,
				Code:      "CUSTOM_SOURCE",
				Message:   err.Error(),
				CheckedAt: time.Now().UnixMilli(),
			}
		} else {
			result = updatecheck.Result{
				OK:        true,
				CheckedAt: time.Now().UnixMilli(),
				Release:   release,
			}
		}
	} else {
		result = s.update.Check(r.Context())
	}
	response := updateResponse{
		Result:  result,
		Current: s.cfg.Version,
		Edition: s.cfg.Edition,
	}
	if result.OK && result.Release != nil {
		page := result.Release.URL
		if page == "" {
			page = updatecheck.DefaultReleasePage
		}
		summary := updatecheck.BuildSummary(result.Release, s.cfg.Version, s.cfg.Edition, page)
		// BuildSummary 默认只放行 https 发布页；自定义源本身已由用户明确配置为 http/https，
		// 它的发布页沿用同一协议，不能因为不是 https 就静默换成官方发布页。
		if custom != "" && summary.PageURL == "" && updatecheck.IsHTTPURL(page) {
			summary.PageURL = page
		}
		response.Summary = &summary
	}
	writeJSON(w, http.StatusOK, response, nil)
}
