package proxy

import (
	"encoding/json"
	"fmt"
)

// normalizeAnthropicError preserves provider diagnostics while giving clients
// a standard Anthropic error envelope. Do not silently remove request options
// when a provider rejects them.
func normalizeAnthropicError(payload map[string]any, status int) (map[string]any, string) {
	typ := "api_error"
	switch status {
	case 400, 422:
		typ = "invalid_request_error"
	case 401:
		typ = "authentication_error"
	case 403:
		typ = "permission_error"
	case 404:
		typ = "not_found_error"
	case 429:
		typ = "rate_limit_error"
	}
	detail, _ := payload["error"].(map[string]any)
	if detail == nil {
		detail = payload
	}
	message, _ := detail["message"].(string)
	if message == "" {
		message, _ = payload["error"].(string)
	}
	if message == "" {
		message = fmt.Sprintf("Upstream returned status %d", status)
	}
	errValue := map[string]any{"type": typ, "message": message}
	if detail != nil {
		// Preserve the original nested Anthropic error fields.
		if _, ok := payload["error"].(map[string]any); ok {
			for k, v := range detail {
				errValue[k] = v
			}
		}
		if code, ok := detail["code"]; ok {
			errValue["code"] = code
			message = fmt.Sprintf("%v: %s", code, message)
		}
	}
	envelope := map[string]any{"type": "error", "error": errValue}
	if id, ok := payload["request_id"]; ok {
		envelope["request_id"] = id
		message += fmt.Sprintf(" (request_id: %v)", id)
	}
	return envelope, message
}

func anthropicHTTPError(body []byte, status int) (logData, clientData []byte, message string) {
	var payload map[string]any
	if json.Unmarshal(body, &payload) == nil && payload != nil {
		logData = body
	} else {
		logData, _ = json.Marshal(map[string]any{"raw": string(body)})
		// Some providers send SSE even for a non-200 response. Parse only
		// until the first error envelope and retain no list of event payloads.
		payload = nil
		decoder := sseDecoder{emit: func(name string, data []byte) {
			if payload != nil {
				return
			}
			var ev object
			if json.Unmarshal(data, &ev) == nil && (name == "error" || ev["type"] == "error") {
				payload = ev
			}
		}}
		decoder.feed(body)
		decoder.finish()
	}
	envelope, message := normalizeAnthropicError(payload, status)
	clientData, _ = json.Marshal(envelope)
	return logData, clientData, message
}
