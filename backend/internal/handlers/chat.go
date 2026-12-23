// Package handlers contains the gin.HandlerFunc implementations for every
// route exposed by the gateway.
package handlers

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"

	"github.com/lys1313013/llm-gateway/backend/internal/config"
	"github.com/lys1313013/llm-gateway/backend/internal/db"
	hdrpkg "github.com/lys1313013/llm-gateway/backend/internal/headers"
	"github.com/lys1313013/llm-gateway/backend/internal/middleware"
	gatewaymodels "github.com/lys1313013/llm-gateway/backend/internal/models"
	"github.com/lys1313013/llm-gateway/backend/internal/proxy"
)

// resolveSessionID 按配置顺序扫描 SESSION_ID_HEADERS，返回第一个非空值。
// 集中到一处，方便部署方同时识别多种上游客户端（例如 Claude Code 的
// X-Claude-Code-Session-Id 以及自定义 Agent 的 X-Agent-Session-Id）。
func resolveSessionID(c *gin.Context) string {
	for _, name := range config.Get().SessionIDHeaders {
		if v := strings.TrimSpace(c.GetHeader(name)); v != "" {
			// PostgreSQL session_id is varchar(128). A digest preserves grouping
			// without conflating long identifiers that share the same prefix.
			if !utf8.ValidString(v) || utf8.RuneCountInString(v) > 128 {
				return fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(v)))
			}
			return v
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// /v1/models
// ---------------------------------------------------------------------------

func ListModels(c *gin.Context) {
	// 与转发前的授权闸门保持一致：列表里出现的就是你能调的。root 也不例外
	// —— 它按自己所属团队过滤，没有全量视角。
	modelRecords, err := db.GetActiveExposedModelsForTeam(c.Request.Context(), middleware.GetTeamID(c))
	if err != nil {
		slog.Error("list models", "err", err)
		proxyError(c, "openai", http.StatusInternalServerError, "internal_server_error", "Model list unavailable")
		return
	}
	data := make([]gin.H, 0, len(modelRecords))
	for _, m := range modelRecords {
		data = append(data, gin.H{
			"id":       m.ModelID,
			"object":   "model",
			"created":  m.CreateTime.Unix(),
			"owned_by": m.OwnedBy,
		})
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": data})
}

// ---------------------------------------------------------------------------
// 转发前授权
// ---------------------------------------------------------------------------

// requireModelAccess 是转发入口的真授权闸门：模型必须出现在调用者所属团队的
// exposed_model 清单里且 is_active。没有"全局模型"，root 也不豁免 —— root 按
// 自己所属团队校验，未分配团队的用户一律拒绝。
//
// 位置在模型名提取之后、selectRoute 之前：先授权再路由，未授权的模型不该
// 从错误码里泄漏"上游到底有没有配这条路由"。
func requireModelAccess(c *gin.Context, model, protocol string) bool {
	teamID := middleware.GetTeamID(c)
	if teamID == nil {
		return proxyError(c, protocol, http.StatusForbidden, "permission_error",
			fmt.Sprintf("Model '%s' is not available: this account is not assigned to any team", model))
	}
	ok, err := db.IsModelExposedToTeam(c.Request.Context(), model, *teamID)
	if err != nil {
		slog.Error("model access check", "err", err, "model", model)
		return proxyError(c, protocol, http.StatusInternalServerError, "internal_server_error", "Model access check failed")
	}
	if !ok {
		return proxyError(c, protocol, http.StatusForbidden, "permission_error",
			fmt.Sprintf("Model '%s' is not available to your team", model))
	}
	return true
}

// routeTeamID 取调用者团队 id。闸门已保证走到这里的人有团队；万一没有，返回
// 0 —— 没有任何路由归属 0 团队，结果是无匹配（404），不会退化成"全局路由"。
func routeTeamID(c *gin.Context) int {
	if id := middleware.GetTeamID(c); id != nil {
		return *id
	}
	return 0
}

// Bound requests even when clients talk directly to Go or use chunked transfer.
const maxRequestBytes = 100 << 20

func readBody(c *gin.Context, protocol string, limit int64) ([]byte, bool) {
	var body []byte
	var err error
	if c.Request.ContentLength > limit {
		err = &http.MaxBytesError{Limit: limit}
	} else {
		body, err = io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	}
	if err == nil {
		return body, true
	}
	status, msg := http.StatusBadRequest, "Request body must be JSON"
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		status, msg = http.StatusRequestEntityTooLarge, "Request body too large"
	}
	if protocol == "" {
		c.JSON(status, gin.H{"success": false, "message": msg})
	} else {
		proxyError(c, protocol, status, "invalid_request_error", msg)
	}
	return nil, false
}

func proxyError(c *gin.Context, protocol string, status int, kind, message string) bool {
	out := gin.H{"error": gin.H{"message": message, "type": kind}}
	if protocol == "anthropic" {
		out["type"] = "error"
	}
	c.JSON(status, out)
	return false
}

func ChatCompletions(c *gin.Context)   { publicRequest(c, "openai") }
func AnthropicMessages(c *gin.Context) { publicRequest(c, "anthropic") }
func Responses(c *gin.Context)         { publicRequest(c, "responses") }

func publicRequest(c *gin.Context, protocol string) {
	body, ok := readBody(c, protocol, maxRequestBytes)
	if !ok {
		return
	}
	model, stream, err := proxy.InspectRequest(body)
	if err != nil || model == "" {
		proxyError(c, protocol, http.StatusBadRequest, "invalid_request_error", "A JSON object with a model and optional boolean stream is required")
		return
	}
	if !requireModelAccess(c, model, protocol) {
		return
	}
	forwardRequest(c, body, model, protocol, routeTeamID(c), stream, false)
}

// The DB orders routes by priority and ID. A matching pattern without an
// endpoint for this protocol must not shadow a later eligible route.
func selectRoute(routes []gatewaymodels.ModelRoute, model, protocol string) (*gatewaymodels.ModelRoute, string) {
	for i := range routes {
		r := &routes[i]
		var base *string
		switch protocol {
		case "openai":
			base = r.OpenAIBaseURL
		case "anthropic":
			base = r.AnthropicBaseURL
		case "responses":
			base = r.ResponsesBaseURL
		}
		if base == nil || *base == "" || !matchModel(r.ModelPattern, model) {
			continue
		}
		switch protocol {
		case "openai":
			return r, buildOpenAITargetURL(base)
		case "anthropic":
			return r, buildAnthropicTargetURL(*base)
		case "responses":
			return r, buildResponsesTargetURL(base)
		}
	}
	return nil, ""
}

// Public and management requests have separate permission checks. Both
// forward only after the caller has established an authorized team.
func forwardRequest(c *gin.Context, body []byte, model, protocol string, teamID int, stream, test bool) {
	routes, err := db.GetActiveRoutes(c.Request.Context(), teamID)
	if err != nil {
		slog.Error("get active routes", "err", err, "team_id", teamID)
		proxyError(c, protocol, http.StatusServiceUnavailable, "api_error", "Route lookup unavailable")
		return
	}
	route, target := selectRoute(routes, model, protocol)
	if route == nil {
		kind := "invalid_request_error"
		if protocol == "anthropic" {
			kind = "not_found_error"
		}
		proxyError(c, protocol, http.StatusNotFound, kind, fmt.Sprintf("No route matched for model '%s'", model))
		return
	}
	cfg := gatewaymodels.ProxyConfig{
		RequestModel: model, RequestStream: stream,
		TargetURL: target, APIKey: strDeref(route.APIKey), Timeout: route.Timeout,
		LogRequests: route.LogRequests, LogResponses: route.LogResponses,
		Model: defaultStr(strDeref(route.TargetModel), model), Protocol: protocol,
		ProviderID: route.ProviderID, ProviderName: strDeref(route.ProviderName),
		UserID: c.GetInt(middleware.CtxUserID),
	}
	if !test {
		cfg.SessionID = resolveSessionID(c)
		cfg.ClientAPIKeyID = c.GetInt(middleware.CtxAPIKeyID)
		if cfg.LogRequests {
			cfg.RequestHeaders = hdrpkg.FromHTTPHeader(c.Request.Header)
		}
	}
	handle := proxy.HandleOpenAI
	switch protocol {
	case "anthropic":
		cfg.AnthropicVersion = defaultStr(c.GetHeader("anthropic-version"), "2023-06-01")
		handle = proxy.HandleAnthropic
	case "responses":
		handle = proxy.HandleResponses
	}
	status, headers, rc, stream, err := handle(c.Request.Context(), body, cfg)
	if err != nil {
		slog.Error("proxy failure", "protocol", protocol, "err", err)
		proxyError(c, protocol, http.StatusInternalServerError, "internal_server_error", "Proxy request failed")
		return
	}
	if rc == nil {
		proxyError(c, protocol, status, "api_error", "upstream error")
		return
	}
	if stream {
		writeStream(c, status, headers, rc)
		return
	}
	defer rc.Close()
	// Non-streaming proxy responses are already fully buffered.
	c.DataFromReader(status, -1, "application/json", rc, nil)
}

func writeStream(c *gin.Context, status int, headers http.Header, body io.ReadCloser) {
	defer body.Close()
	h := c.Writer.Header()
	for k, v := range headers {
		// Don't forward hop-by-hop headers
		if strings.EqualFold(k, "Content-Length") || strings.EqualFold(k, "Connection") {
			continue
		}
		for _, vv := range v {
			h.Add(k, vv)
		}
	}
	if h.Get("Content-Type") == "" {
		h.Set("Content-Type", "text/event-stream")
	}
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	c.Writer.WriteHeader(status)
	flusher, _ := c.Writer.(http.Flusher)
	buf := make([]byte, 4096)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if _, werr := c.Writer.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				slog.Error("stream read", "err", err)
			}
			return
		}
	}
}

func buildOpenAITargetURL(base *string) string {
	b := strings.TrimRight(strDeref(base), "/")
	if strings.HasSuffix(b, "/chat/completions") {
		return b
	}
	return b + "/chat/completions"
}

func strDeref(p *string, def ...string) string {
	if p != nil {
		return *p
	}
	if len(def) > 0 {
		return def[0]
	}
	return ""
}

// matchModel reports whether model matches the given glob pattern.
// Unlike path.Match, it treats '/' as an ordinary character so that
// "tencent*" correctly matches "tencent/hy3:free".
func matchModel(pattern, model string) bool {
	// Convert glob to regex: escape everything then replace \* with .* and \? with .
	if !strings.ContainsAny(pattern, "*?") {
		return pattern == model
	}
	escaped := regexp.QuoteMeta(pattern)
	escaped = strings.ReplaceAll(escaped, `\*`, ".*")
	escaped = strings.ReplaceAll(escaped, `\?`, ".")
	re, err := regexp.Compile("^" + escaped + "$")
	if err != nil {
		return false
	}
	return re.MatchString(model)
}

func defaultStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func buildResponsesTargetURL(base *string) string {
	b := strings.TrimRight(strDeref(base), "/")
	if strings.HasSuffix(b, "/responses") {
		return b
	}
	return b + "/responses"
}
