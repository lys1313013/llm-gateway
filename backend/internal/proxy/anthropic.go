package proxy

import (
	"encoding/json"
	"strings"
)

type anthropicBlock struct {
	fields object
	value  strings.Builder
	key    string
}

type anthropicCapture struct {
	id, model, role, stopReason, stopSequence any
	blocks                                    map[int]*anthropicBlock
}

func (a *anthropicCapture) event(c *streamCapture, name string, ev object, size int) {
	index := number(ev["index"])
	switch name {
	case "message_start":
		c.started = true
		msg, _ := ev["message"].(object)
		a.id, a.model, a.role = msg["id"], msg["model"], msg["role"]
		c.usage, _ = msg["usage"].(object)
	case "content_block_start":
		if !c.reserve(size + 512) {
			return
		}
		if a.blocks == nil {
			a.blocks = make(map[int]*anthropicBlock)
		}
		fields, _ := ev["content_block"].(object)
		if fields == nil {
			fields = object{}
		}
		a.blocks[index] = &anthropicBlock{fields: fields}
	case "content_block_delta":
		block := a.blocks[index]
		if block == nil {
			if !c.truncated {
				c.fail("missing Anthropic content block start")
			}
			return
		}
		delta, _ := ev["delta"].(object)
		var key, value string
		switch delta["type"] {
		case "text_delta":
			key, value = "text", text(delta["text"])
		case "input_json_delta":
			key, value = "input", text(delta["partial_json"])
		case "thinking_delta":
			key, value = "thinking", text(delta["thinking"])
		case "signature_delta":
			if signature := text(delta["signature"]); c.reserve(len(signature)) {
				block.fields["signature"] = signature
			}
			return
		default:
			return
		}
		if block.key == "" {
			block.key = key
			block.value.WriteString(text(block.fields[key]))
		}
		c.append(&block.value, value)
	case "message_delta":
		delta, _ := ev["delta"].(object)
		a.stopReason, a.stopSequence = delta["stop_reason"], delta["stop_sequence"]
		if usage, ok := ev["usage"].(object); ok {
			if c.usage == nil {
				c.usage = object{}
			}
			// Anthropic usage in message_delta is cumulative, not additive.
			for _, key := range []string{"input_tokens", "output_tokens", "cache_creation_input_tokens", "cache_read_input_tokens"} {
				if value, ok := usage[key].(float64); ok {
					c.usage[key] = value
				}
			}
		}
	case "message_stop":
		c.terminal = true
	}
}

func (a *anthropicCapture) result() object {
	content := make([]any, 0, len(a.blocks))
	for _, index := range indexes(a.blocks) {
		block := a.blocks[index]
		if block.key != "" {
			value := block.value.String()
			block.fields[block.key] = value
			if block.key == "input" && json.Valid([]byte(value)) {
				block.fields["input"] = json.RawMessage(value)
			}
		}
		content = append(content, block.fields)
	}
	out := object{"type": "message", "id": a.id, "model": a.model, "role": "assistant", "content": content, "stop_reason": a.stopReason}
	if a.role != nil {
		out["role"] = a.role
	}
	if a.stopSequence != nil {
		out["stop_sequence"] = a.stopSequence
	}
	return out
}
