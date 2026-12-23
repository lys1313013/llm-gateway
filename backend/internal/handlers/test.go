package handlers

import (
	"encoding/json"
	"math"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/lys1313013/llm-gateway/backend/internal/middleware"
)

// testRouteTeamID permits an explicit cross-team target only for root. Team
// admins may test their own routes before exposure; common users must pass the
// same model authorization as /v1 below.
func testRouteTeamID(c *gin.Context, data map[string]any) (int, bool) {
	role := middleware.GetUserRole(c)
	if c.GetInt(middleware.CtxUserID) <= 0 || role < 1 || role > 3 {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"type": "permission_error", "message": "Invalid caller"}})
		return 0, false
	}
	teamID := routeTeamID(c)
	if raw, present := data["team_id"]; present {
		value, valid := raw.(float64)
		if !valid || value <= 0 || value >= float64(math.MaxInt) || math.Trunc(value) != value {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"type": "invalid_request_error", "message": "team_id must be a positive integer"}})
			return 0, false
		}
		requested := int(value)
		if role != 1 && requested != teamID {
			c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"type": "permission_error", "message": "Cannot test another team's routes"}})
			return 0, false
		}
		teamID = requested
	}
	if teamID <= 0 {
		c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"type": "permission_error", "message": "A team is required to test models"}})
		return 0, false
	}
	return teamID, true
}

func TestChat(c *gin.Context)     { testRequest(c, "openai") }
func TestMessages(c *gin.Context) { testRequest(c, "anthropic") }

func testRequest(c *gin.Context, protocol string) {
	body, ok := readBody(c, protocol, maxRequestBytes)
	if !ok {
		return
	}
	// Strip management metadata without rounding numeric arguments in the payload.
	var fields map[string]json.RawMessage
	var model string
	if json.Unmarshal(body, &fields) != nil || json.Unmarshal(fields["model"], &model) != nil || model == "" {
		proxyError(c, protocol, http.StatusBadRequest, "invalid_request_error", "A JSON object with a model is required")
		return
	}
	var stream bool
	if raw, present := fields["stream"]; present && json.Unmarshal(raw, &stream) != nil {
		proxyError(c, protocol, http.StatusBadRequest, "invalid_request_error", "Invalid stream flag")
		return
	}
	selector := map[string]any{}
	if raw, present := fields["team_id"]; present {
		var team any
		if json.Unmarshal(raw, &team) != nil {
			proxyError(c, protocol, http.StatusBadRequest, "invalid_request_error", "Invalid team_id")
			return
		}
		selector["team_id"] = team
		delete(fields, "team_id")
		body, _ = json.Marshal(fields)
	}
	team, ok := testRouteTeamID(c, selector)
	if !ok || (middleware.GetUserRole(c) == 3 && !requireModelAccess(c, model, protocol)) {
		return
	}
	forwardRequest(c, body, model, protocol, team, stream, true)
}
