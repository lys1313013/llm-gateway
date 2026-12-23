package proxy

import "strings"

type responsesCapture struct {
	content     strings.Builder
	calls       toolCalls
	itemIndexes map[string]int
	terminal    object
}

// Responses item.id is the stream correlation key. The model-visible tool
// result is linked by call_id, which can be different from the item id.
func (a *responsesCapture) tool(c *streamCapture, ev, item object) *functionCall {
	id := text(ev["item_id"])
	if id == "" {
		id = text(item["id"])
	}
	index, known := a.itemIndexes[id]
	if !known {
		if _, ok := ev["output_index"]; ok {
			index = number(ev["output_index"])
		} else if item != nil {
			index = len(a.calls)
		} else if len(a.calls) == 1 {
			index = indexes(a.calls)[0]
		} else {
			c.fail("ambiguous Responses tool call")
			return nil
		}
		if id != "" && c.reserve(len(id)+64) {
			if a.itemIndexes == nil {
				a.itemIndexes = make(map[string]int)
			}
			a.itemIndexes[id] = index
		}
	}
	call := a.calls.get(c, index)
	if call == nil {
		return nil
	}
	if item == nil {
		item = ev
	}
	callID := text(item["call_id"])
	if callID == "" && call.id == "" {
		callID = id
	}
	if callID != "" && c.reserve(len(callID)) {
		call.id = callID
	}
	if name := text(item["name"]); name != "" {
		call.name.Reset()
		c.append(&call.name, name)
	}
	if args, ok := item["arguments"].(string); ok && c.reserve(len(args)) {
		call.arguments.Reset()
		call.arguments.WriteString(args)
	}
	return call
}

func (a *responsesCapture) event(c *streamCapture, name string, ev object, size int) {
	switch name {
	case "response.output_text.delta":
		c.append(&a.content, ev["delta"])
	case "response.output_text.done":
		if a.content.Len() == 0 {
			c.append(&a.content, ev["text"])
		}
	case "response.output_item.added", "response.output_item.done":
		item, _ := ev["item"].(object)
		if item["type"] == "function_call" {
			a.tool(c, ev, item)
		}
	case "response.function_call_arguments.delta", "response.function_call_arguments.done":
		call := a.tool(c, ev, nil)
		if call != nil && name == "response.function_call_arguments.delta" {
			c.append(&call.arguments, ev["delta"])
		}
	case "response.completed", "response.incomplete", "response.failed", "response.cancelled":
		c.terminal = true
		r, _ := ev["response"].(object)
		if name != "response.completed" || r == nil || r["error"] != nil || r["status"] == "failed" || r["status"] == "incomplete" || r["status"] == "cancelled" {
			c.fail("upstream " + name)
		}
		if usage, ok := r["usage"].(object); ok {
			c.usage = usage
		}
		// A complete terminal object supersedes deltas, even if the running
		// capture had reached its budget. Its own size is bounded by the decoder.
		if output, ok := r["output"].([]any); ok && len(output) > 0 {
			*a = responsesCapture{terminal: r}
			c.truncated = false
		} else if c.reserve(size) {
			a.terminal = r
		} else {
			a.terminal = object{"status": r["status"], "error": r["error"]}
		}
	}
}

func (a *responsesCapture) result() object {
	if a.terminal != nil && a.content.Len() == 0 && len(a.calls) == 0 {
		return a.terminal
	}
	out := object{"role": "assistant", "content": a.content.String()}
	a.calls.write(out)
	for _, field := range []string{"id", "status", "error", "incomplete_details"} {
		if val, ok := a.terminal[field]; ok {
			out[field] = val
		}
	}
	return out
}
