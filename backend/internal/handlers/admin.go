package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"

	"github.com/lys1313013/llm-gateway/backend/internal/config"
	"github.com/lys1313013/llm-gateway/backend/internal/db"
	"github.com/lys1313013/llm-gateway/backend/internal/middleware"
	"github.com/lys1313013/llm-gateway/backend/internal/models"
	"github.com/lys1313013/llm-gateway/backend/internal/quota"
)

// ---------------------------------------------------------------------------
// Provider CRUD
// ---------------------------------------------------------------------------

func ListProviders(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	xs, err := db.GetProviders(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, xs)
}

func GetProvider(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	p, err := db.GetProvider(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && p == nil) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, p)
}

func CreateProvider(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	var in db.CreateProviderInput
	if !bindJSON(c, &in) {
		return
	}
	p, err := db.CreateProvider(c.Request.Context(), in)
	if err != nil {
		// PostgreSQL diagnostics for writes may include credential values.
		serverError(c, errors.New("create provider"))
		return
	}
	ok(c, p)
}

func UpdateProvider(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	var in db.UpdateProviderInput
	if !bindJSON(c, &in) {
		return
	}
	p, err := db.UpdateProvider(c.Request.Context(), id, in)
	switch {
	case errors.Is(err, db.ErrNotFound):
		notFound(c, "provider not found")
		return
	case errors.Is(err, db.ErrProviderDestination), errors.Is(err, db.ErrProviderInput):
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": err.Error()})
		return
	case err != nil:
		serverError(c, errors.New("update provider"))
		return
	}
	ok(c, p)
}

func DeleteProvider(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	if err := db.DeleteProvider(c.Request.Context(), id); err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ListProviderPresets returns the preset catalog used to pre-fill the
// new-provider form. Order matches the file. An empty list is a valid
// response — the UI just hides the preset selector.
func ListProviderPresets(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	presets, err := config.LoadPresets()
	if err != nil {
		// A missing file is non-fatal: the UI just won't offer presets.
		slog.Warn("presets unavailable", "err", err)
		ok(c, []any{})
		return
	}
	ok(c, presets)
}

// ---------------------------------------------------------------------------
// Model route CRUD
// ---------------------------------------------------------------------------

func ListRoutes(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	// root 是平台管理员，看全量；其他角色只看自己团队的路由。
	var xs []models.ModelRoute
	var err error
	if middleware.GetUserRole(c) == 1 {
		xs, err = db.GetAllRoutes(c.Request.Context())
	} else if teamID := middleware.GetTeamID(c); teamID != nil {
		xs, err = db.GetRoutes(c.Request.Context(), *teamID)
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if xs == nil {
		xs = []models.ModelRoute{}
	}
	ok(c, xs)
}

func GetRoute(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	r, err := db.GetRoute(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && r == nil) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if !canAccessTeam(c, r.TeamID) {
		forbidden(c, "该路由不属于你的团队")
		return
	}
	ok(c, r)
}

func validRouteNumbers(c *gin.Context, timeout, priority *int) bool {
	if timeout != nil && (*timeout != -1 && *timeout <= 0 || *timeout > math.MaxInt32) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "超时时间必须为 -1 或 32 位正整数"})
		return false
	}
	if priority != nil && (*priority < math.MinInt32 || *priority > math.MaxInt32) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "优先级必须为 32 位整数"})
		return false
	}
	return true
}

func CreateRoute(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	var in db.CreateRouteInput
	if !bindJSON(c, &in) || !validRouteNumbers(c, in.Timeout, in.Priority) {
		return
	}
	teamID, proceed := resolveTargetTeam(c, in.TeamID)
	if !proceed {
		return
	}
	in.TeamID = teamID
	r, err := db.CreateRoute(c.Request.Context(), in)
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, r)
}

func UpdateRoute(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	existing, err := db.GetRoute(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && existing == nil) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if !canAccessTeam(c, existing.TeamID) {
		forbidden(c, "该路由不属于你的团队")
		return
	}
	var in db.UpdateRouteInput
	if !bindJSON(c, &in) || !validRouteNumbers(c, in.Timeout, in.Priority) {
		return
	}
	if middleware.GetUserRole(c) != 1 {
		// 非 root 不能把路由挪走。请求体里写了别的团队就直接拒，而不是静默改写
		// —— 静默改写会让调用方以为迁移成功了。
		if in.TeamID != nil && *in.TeamID != existing.TeamID {
			forbidden(c, "只能把路由保留在本团队")
			return
		}
		in.TeamID = nil
	} else if in.TeamID != nil && *in.TeamID <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "team_id 必须是正整数"})
		return
	}
	in.ExpectedTeamID = &existing.TeamID
	r, err := db.UpdateRoute(c.Request.Context(), id, in)
	if errors.Is(err, db.ErrNotFound) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, r)
}

func DeleteRoute(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	r, err := db.GetRoute(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && r == nil) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if !canAccessTeam(c, r.TeamID) {
		forbidden(c, "该路由不属于你的团队")
		return
	}
	if err := db.DeleteRoute(c.Request.Context(), id, r.TeamID); errors.Is(err, db.ErrNotFound) {
		notFound(c, "Not found")
		return
	} else if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ---------------------------------------------------------------------------
// Exposed model CRUD
// ---------------------------------------------------------------------------

func ListExposedModels(c *gin.Context) {
	var xs []models.ExposedModel
	var err error
	if middleware.GetUserRole(c) == 1 {
		// root 也走带 team 的查询，否则前端拿不到 team_name，只能显示「团队 #id」
		xs, err = db.GetAllExposedModelsWithTeam(c.Request.Context())
	} else {
		teamID := middleware.GetTeamID(c)
		xs, err = db.GetExposedModelsForTeam(c.Request.Context(), teamID)
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if xs == nil {
		xs = []models.ExposedModel{}
	}
	ok(c, xs)
}

func GetExposedModel(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	m, err := db.GetExposedModel(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && m == nil) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if !canAccessTeam(c, m.TeamID) {
		forbidden(c, "该模型不属于你的团队")
		return
	}
	ok(c, m)
}

func CreateExposedModel(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	var in db.CreateExposedModelInput
	if !bindJSON(c, &in) {
		return
	}
	teamID, proceed := resolveTargetTeam(c, in.TeamID)
	if !proceed {
		return
	}
	in.TeamID = teamID
	// 唯一性是 (model_id, team_id)：同名模型别的团队可以各自登记一条，所以
	// 查重必须带上团队，否则会把合法请求误判成 409。
	if existing, _ := db.GetExposedModelByNameAndTeam(c.Request.Context(), in.ModelID, teamID); existing != nil {
		// 报错要说清那条记录在哪。列表按团队过滤、按 id 升序分页，新记录可能
		// 落在后面的页码上；只说「已存在」会让人在自己的列表里白找。
		state := "启用中"
		if !existing.IsActive {
			state = "已停用"
		}
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"message": "model_id '" + in.ModelID + "' 在本团队已存在（ID " + strconv.Itoa(existing.ID) + "，" +
				teamLabel(c.Request.Context(), teamID) + "，" + state + "），不能重复添加",
		})
		return
	}
	m, err := db.CreateExposedModel(c.Request.Context(), in)
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, m)
}

func UpdateExposedModel(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	existing, err := db.GetExposedModel(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && existing == nil) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if !canAccessTeam(c, existing.TeamID) {
		forbidden(c, "该模型不属于你的团队")
		return
	}
	var in db.UpdateExposedModelInput
	if !bindJSON(c, &in) {
		return
	}
	// 目标团队：请求体指定则迁移过去（root 用来跨团队搬记录），否则原地不动。
	// 未提供的字段由 db 层的 COALESCE 兜住，不会被清空。
	targetTeam := existing.TeamID
	if in.TeamID != nil {
		if *in.TeamID <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "team_id 必须是正整数"})
			return
		}
		if !canAccessTeam(c, *in.TeamID) {
			forbidden(c, "只能把模型保留在本团队")
			return
		}
		targetTeam = *in.TeamID
	}
	if in.ModelID != nil {
		if *in.ModelID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "model_id 不能为空"})
			return
		}
		// 改 model_id 也要查重，否则撞唯一索引会返回裸 500（SQLSTATE 23505）
		if *in.ModelID != existing.ModelID {
			if dup, _ := db.GetExposedModelByNameAndTeam(c.Request.Context(), *in.ModelID, targetTeam); dup != nil {
				c.JSON(http.StatusConflict, gin.H{
					"success": false,
					"message": "model_id '" + *in.ModelID + "' 在" + teamLabel(c.Request.Context(), targetTeam) +
						" 已存在（ID " + strconv.Itoa(dup.ID) + "），不能重复",
				})
				return
			}
		}
	}
	m, err := db.UpdateExposedModel(c.Request.Context(), id, existing.TeamID, in)
	if errors.Is(err, db.ErrNotFound) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, m)
}

func DeleteExposedModel(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	m, err := db.GetExposedModel(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && m == nil) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if !canAccessTeam(c, m.TeamID) {
		forbidden(c, "该模型不属于你的团队")
		return
	}
	if err := db.DeleteExposedModel(c.Request.Context(), id, m.TeamID); errors.Is(err, db.ErrNotFound) {
		notFound(c, "Not found")
		return
	} else if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func UpdateExposedModelTestTime(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	existing, err := db.GetExposedModel(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || (err == nil && existing == nil) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	if !canAccessTeam(c, existing.TeamID) {
		forbidden(c, "该模型不属于你的团队")
		return
	}
	var in struct {
		Protocol string `json:"protocol"`
		Status   string `json:"status"`
	}
	if !bindJSON(c, &in) {
		return
	}
	if in.Protocol != "openai" && in.Protocol != "anthropic" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "protocol must be openai or anthropic",
		})
		return
	}
	if in.Status == "" {
		in.Status = "success"
	}
	if in.Status != "success" && in.Status != "failed" {
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": "status must be success or failed",
		})
		return
	}
	m, err := db.UpdateExposedModelTestTime(c.Request.Context(), id, existing.TeamID, in.Protocol, in.Status)
	if errors.Is(err, db.ErrNotFound) {
		notFound(c, "Not found")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, m)
}

// ---------------------------------------------------------------------------
// Quota
// ---------------------------------------------------------------------------

// ListProviderQuotas returns the cached quota snapshot for every provider.
// The frontend uses this for the top-of-page overview card.
func ListProviderQuotas(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	providers, err := db.GetProviders(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	fetcher := quota.Global()
	out := make([]gin.H, 0, len(providers))
	for _, p := range providers {
		snap, ok := fetcher.Cached(p)
		out = append(out, gin.H{
			"provider_id":    p.ID,
			"provider_name":  p.Name,
			"has_config":     quota.HasConfig(p),
			"openai_billing": quota.UsesOpenAIBilling(p),
			"is_active":      p.IsActive,
			"snapshot":       snap,
			"present":        ok,
		})
	}
	ok(c, out)
}

// GetProviderQuota returns the cached snapshot for a single provider.
func GetProviderQuota(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	p, err := db.GetProvider(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	var snap quota.Snapshot
	var cached bool
	if p != nil {
		snap, cached = quota.Global().Cached(*p)
	}
	if !cached {
		c.JSON(http.StatusNotFound, gin.H{
			"success": false,
			"message": "no quota snapshot cached for this provider",
		})
		return
	}
	ok(c, gin.H{"provider_id": id, "snapshot": snap, "present": true})
}

// RefreshProviderQuota synchronously re-fetches quota for a single provider
// and updates the cache. Uses the request context so the client can cancel.
func RefreshProviderQuota(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	p, err := db.GetProvider(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	if p == nil {
		notFound(c, "provider not found")
		return
	}
	fetcher := quota.Global()
	if !quota.HasConfig(*p) {
		message := "provider has no quota_url configured"
		if quota.UsesOpenAIBilling(*p) {
			message = "请在产商的配额面板配置 OpenAI Admin API Key"
		}
		c.JSON(http.StatusBadRequest, gin.H{
			"success": false,
			"message": message,
		})
		return
	}
	fetcher.RefreshOne(c.Request.Context(), *p)
	// Refresh may have rotated the stored credentials. Verify that the
	// snapshot still belongs to the current configuration.
	p, err = db.GetProvider(c.Request.Context(), id)
	if err != nil {
		serverError(c, errors.New("read provider after refresh"))
		return
	}
	if p == nil {
		notFound(c, "provider not found")
		return
	}
	snap, cached := fetcher.Cached(*p)
	if !cached {
		c.JSON(http.StatusConflict, gin.H{"success": false, "message": "产商配置已变更，请刷新后重试"})
		return
	}
	if snap.LastError != "" {
		c.JSON(http.StatusBadGateway, gin.H{
			"success":  false,
			"message":  snap.LastError,
			"snapshot": snap,
		})
		return
	}
	ok(c, gin.H{"provider_id": id, "snapshot": snap, "present": true})
}

func UpdateProviderOpenAIAdminKey(c *gin.Context) {
	middleware.RequireRoot(c)
	if c.IsAborted() {
		return
	}
	key := ""
	if c.Request.Method == http.MethodPut {
		var input struct {
			AdminAPIKey string `json:"admin_api_key"`
		}
		// Keep request parsing errors generic so a rejected credential is never echoed.
		if !bindJSON(c, &input) {
			return
		}
		key = strings.TrimSpace(input.AdminAPIKey)
		if key == "" || len(key) > 512 || strings.ContainsFunc(key, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "请输入有效的 OpenAI Admin API Key"})
			return
		}
	}
	id, _ := strconv.Atoi(c.Param("id"))
	ctx := c.Request.Context()
	p, err := db.GetProvider(ctx, id)
	if err != nil {
		serverError(c, err)
		return
	}
	if p == nil {
		notFound(c, "provider not found")
		return
	}
	if key != "" && !quota.UsesOpenAIBilling(*p) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "该产商未使用 OpenAI 官方 API 账务查询"})
		return
	}
	if err := db.UpdateProviderOpenAIAdminKey(ctx, *p, key); err != nil {
		if errors.Is(err, db.ErrNotFound) {
			c.JSON(http.StatusConflict, gin.H{"success": false, "message": "产商配置已变更，请刷新后重试"})
			return
		}
		// Database diagnostics for secret writes can include bound values.
		serverError(c, errors.New("save OpenAI Admin API Key"))
		return
	}
	ok(c, gin.H{"configured": key != ""})
}

// ---------------------------------------------------------------------------
// Logs / stats
// ---------------------------------------------------------------------------

func ListLogs(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "50"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	model := c.Query("model")
	protocol := c.Query("protocol")
	statusCode, _ := strconv.Atoi(c.Query("status_code"))
	if model == "" {
		model = c.Query("model_name") // support both
	}
	filter := db.LogListFilter{
		Limit:      limit,
		Offset:     offset,
		Model:      model,
		Protocol:   protocol,
		StatusCode: statusCode,
		Scope:      logScope(c),
	}
	filter.RequestSearch = c.Query("request_search")
	filter.ResponseSearch = c.Query("response_search")
	for _, field := range []struct {
		name string
		dest **time.Time
	}{{"start_time", &filter.StartTime}, {"end_time", &filter.EndTime}} {
		if raw := c.Query(field.name); raw != "" {
			parsed, err := time.Parse(time.RFC3339Nano, raw)
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": field.name + " must be an RFC3339 timestamp with timezone"})
				return
			}
			*field.dest = &parsed
		}
	}
	if filter.StartTime != nil && filter.EndTime != nil && filter.StartTime.After(*filter.EndTime) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "start_time must not be after end_time"})
		return
	}
	logs, err := db.GetLogs(c.Request.Context(), filter)
	if err != nil {
		serverError(c, err)
		return
	}
	total, err := db.GetLogCount(c.Request.Context(), filter)
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": logs, "total": total})
}

func GetLogDetail(c *gin.Context) {
	id, _ := strconv.Atoi(c.Param("id"))
	log, err := db.GetLogByID(c.Request.Context(), id, logScope(c))
	if err != nil {
		serverError(c, err)
		return
	}
	if log == nil {
		notFound(c, "Not found")
		return
	}
	// json.RawMessage already serializes as JSON; pass through.
	c.JSON(http.StatusOK, gin.H{"success": true, "data": log})
}

// DeleteLog removes a single log row. Logs are append-only audit data, so
// this is intended for cleanup of noisy / test runs, not routine use.
func DeleteLog(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	if id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "invalid log id"})
		return
	}
	if err := db.DeleteLog(c.Request.Context(), id, logScope(c)); err != nil {
		if err == db.ErrNotFound {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Log not found"})
			return
		}
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "message": "已删除"})
}

// DeleteLogs performs a bounded batch deletion with the same role and row
// permissions as DeleteLog. One DELETE statement makes the batch atomic.
func DeleteLogs(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	var in struct {
		IDs []int `json:"ids"`
	}
	if !bindJSON(c, &in) {
		return
	}
	if len(in.IDs) == 0 || len(in.IDs) > 500 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "ids must contain 1 to 500 positive integers"})
		return
	}
	for _, id := range in.IDs {
		if id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "ids must contain 1 to 500 positive integers"})
			return
		}
	}
	deleted, err := db.DeleteLogs(c.Request.Context(), in.IDs, logScope(c))
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, gin.H{"deleted_logs": deleted})
}

// ---------------------------------------------------------------------------
// Sessions — 按 session_id（由配置请求头解析）对 api_logs 进行聚合
// ---------------------------------------------------------------------------

// ListSessions returns visible session summaries ordered by most recent activity.
func ListSessions(c *gin.Context) {
	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "20"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))
	q := c.Query("q")

	sessions, err := db.GetSessions(c.Request.Context(), db.SessionsListFilter{
		Query: q, Limit: limit, Offset: offset, Scope: logScope(c),
	})
	if err != nil {
		serverError(c, err)
		return
	}

	total, err := db.GetSessionCount(c.Request.Context(), q, logScope(c))
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": sessions, "total": total})
}

// GetSession returns all logs belonging to a single session in
// chronological order (id ASC), plus the aggregate meta used by the
// detail page header.
func GetSession(c *gin.Context) {
	sessionID := c.Param("id")
	if sessionID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "session id required"})
		return
	}

	limit, _ := strconv.Atoi(c.DefaultQuery("limit", "100"))
	offset, _ := strconv.Atoi(c.DefaultQuery("offset", "0"))

	meta, err := db.GetSessionMeta(c.Request.Context(), sessionID, logScope(c))
	if err != nil {
		serverError(c, err)
		return
	}
	if meta == nil || meta.RequestCount == 0 {
		c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Session not found"})
		return
	}

	logs, err := db.GetLogsBySession(c.Request.Context(), sessionID, limit, offset, logScope(c))
	if err != nil {
		serverError(c, err)
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    logs,
		"total":   meta.RequestCount,
		"meta":    meta,
	})
}

// DeleteSession removes every log row belonging to a session. The session
// itself is a grouping of api_logs by session_id, so deleting the session
// is implemented as a cascade delete on that column.
func DeleteSession(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	sessionID := c.Param("id")
	if sessionID == "" {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "session id required"})
		return
	}
	deleted, err := db.DeleteLogsBySession(c.Request.Context(), sessionID, logScope(c))
	if err != nil {
		if err == db.ErrNotFound {
			c.JSON(http.StatusNotFound, gin.H{"success": false, "message": "Session not found"})
			return
		}
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "已删除会话",
		"data":    gin.H{"deleted_logs": deleted},
	})
}

func ListStatusCodes(c *gin.Context) {
	codes, err := db.GetDistinctStatusCodes(c.Request.Context(), logScope(c))
	if err != nil {
		serverError(c, err)
		return
	}
	if codes == nil {
		codes = []int{}
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": codes})
}

func TodayStats(c *gin.Context) {
	s, err := db.GetTodayStats(c.Request.Context(), logScope(c))
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "message": "Failed to get stats"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": s})
}

func DailyTokenStats(c *gin.Context) {
	startDate := c.Query("start_date")
	endDate := c.Query("end_date")
	if startDate == "" || endDate == "" {
		zone, err := time.LoadLocation(config.Get().DBTimezone)
		if err != nil {
			serverError(c, err)
			return
		}
		now := time.Now().In(zone)
		if startDate == "" {
			startDate = now.AddDate(0, 0, -6).Format(time.DateOnly)
		}
		if endDate == "" {
			endDate = now.Format(time.DateOnly)
		}
	}

	start, startErr := time.Parse(time.DateOnly, startDate)
	end, endErr := time.Parse(time.DateOnly, endDate)
	if startErr != nil || endErr != nil || end.Before(start) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "日期范围无效"})
		return
	}
	var keyID *int
	if raw, present := c.GetQuery("api_key_id"); present {
		id, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || id <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "API Key ID 无效"})
			return
		}
		n := int(id)
		keyID = &n
	}
	stats, err := db.GetTokenStats(c.Request.Context(), startDate, endDate, keyID, logScope(c))
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, stats)
}

// ---------------------------------------------------------------------------
// Team CRUD
// ---------------------------------------------------------------------------

func ListTeams(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	xs, err := db.GetTeams(c.Request.Context())
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, xs)
}

func GetTeam(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	t, err := db.GetTeam(c.Request.Context(), id)
	if errors.Is(err, db.ErrNotFound) || t == nil {
		notFound(c, "团队不存在")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, t)
}

func CreateTeam(c *gin.Context) {
	middleware.RequireRoot(c)
	if c.IsAborted() {
		return
	}
	var in db.CreateTeamInput
	if !bindJSON(c, &in) {
		return
	}
	t, err := db.CreateTeam(c.Request.Context(), in)
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, t)
}

func UpdateTeam(c *gin.Context) {
	middleware.RequireRoot(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	var in db.UpdateTeamInput
	if !bindJSON(c, &in) {
		return
	}
	t, err := db.UpdateTeam(c.Request.Context(), id, in)
	if err != nil {
		serverError(c, err)
		return
	}
	ok(c, t)
}

func DeleteTeam(c *gin.Context) {
	middleware.RequireRoot(c)
	if c.IsAborted() {
		return
	}
	id, _ := strconv.Atoi(c.Param("id"))
	// 预检：exposed_model / model_route 的外键是 ON DELETE RESTRICT，直接删会
	// 撞 23503 并把裸的 PG 报错透给前端。这里先数一下，给一个能直接行动的提示。
	modelsCount, routesCount, err := db.TeamResourceCounts(c.Request.Context(), id)
	if err != nil {
		serverError(c, err)
		return
	}
	if modelsCount > 0 || routesCount > 0 {
		c.JSON(http.StatusConflict, gin.H{
			"success": false,
			"message": "该团队下还有 " + strconv.Itoa(modelsCount) + " 个模型、" + strconv.Itoa(routesCount) +
				" 条路由，不能删除。请先删除或转移到其他团队。",
		})
		return
	}
	if err := db.DeleteTeam(c.Request.Context(), id); err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

func UpdateUserTeam(c *gin.Context) {
	middleware.RequireAdmin(c)
	if c.IsAborted() {
		return
	}
	userID, err := parseIntParam(c, "user_id")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "无效的用户 ID"})
		return
	}
	// A missing field cannot silently unassign a user. Only explicit null clears it.
	var in struct {
		TeamID json.RawMessage `json:"team_id"`
	}
	if !bindJSON(c, &in) {
		return
	}
	var teamID *int
	if json.Unmarshal(in.TeamID, &teamID) != nil || (teamID != nil && *teamID <= 0) {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "team_id 必须是正整数或 null"})
		return
	}
	if middleware.GetUserRole(c) == 2 {
		own := middleware.GetTeamID(c)
		if own == nil || (teamID != nil && *teamID != *own) {
			forbidden(c, "只能管理本团队的普通用户")
			return
		}
	}
	err = db.AssignUserTeam(c.Request.Context(), c.GetInt(middleware.CtxUserID), userID, teamID)
	if errors.Is(err, db.ErrNotFound) {
		forbidden(c, "用户不存在或无权管理该用户")
		return
	}
	if err != nil {
		serverError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true})
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func ok(c *gin.Context, data any) {
	c.JSON(http.StatusOK, gin.H{"success": true, "data": data})
}

func notFound(c *gin.Context, msg string) {
	c.JSON(http.StatusNotFound, gin.H{"success": false, "message": msg})
}

func forbidden(c *gin.Context, msg string) {
	c.JSON(http.StatusForbidden, gin.H{"success": false, "message": msg})
}

// canAccessTeam 判定调用者能否操作归属 teamID 的记录。root 是平台管理员，可以
// 操作任何团队；admin 只能碰自己团队的记录；没有团队的人碰不了任何记录。
func canAccessTeam(c *gin.Context, teamID int) bool {
	if middleware.GetUserRole(c) == 1 {
		return true
	}
	own := middleware.GetTeamID(c)
	return own != nil && *own == teamID
}

// resolveTargetTeam 决定新建记录归属哪个团队：root 必须显式指定（它是唯一能
// 跨团队建档的角色），其他角色一律强制写自己团队 —— 请求体里的 team_id 被
// 忽略，否则团队管理员能把记录塞进别的团队。
//
// 返回 false 表示已经写好响应，调用方直接 return。
func resolveTargetTeam(c *gin.Context, requested int) (int, bool) {
	if middleware.GetUserRole(c) == 1 {
		if requested <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "必须指定 team_id"})
			return 0, false
		}
		return requested, true
	}
	own := middleware.GetTeamID(c)
	if own == nil {
		forbidden(c, "你尚未被分配到任何团队，无法创建该资源")
		return 0, false
	}
	return *own, true
}

// teamLabel 给团队编号拼一个给人看的名字；查不到就退回 id，不返回空串。
func teamLabel(ctx context.Context, teamID int) string {
	if t, err := db.GetTeam(ctx, teamID); err == nil && t != nil && t.Name != "" {
		return "团队 " + t.Name
	}
	return "团队 #" + strconv.Itoa(teamID)
}

func serverError(c *gin.Context, err error) {
	slog.Error("handler error", "err", err, "path", c.Request.URL.Path)
	c.JSON(http.StatusInternalServerError, gin.H{
		"success": false,
		"message": "internal server error",
	})
}

func bindJSON(c *gin.Context, dst any) bool {
	body, ok := readBody(c, "", maxRequestBytes)
	if !ok {
		return false
	}
	if len(body) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Request body must be JSON"})
		return false
	}
	if err := json.Unmarshal(body, dst); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"success": false, "message": "Request body must be JSON"})
		return false
	}
	return true
}

// sanitizeLog was removed; the model now uses json.RawMessage directly.
