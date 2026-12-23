package proxy

import "strings"

type functionCall struct {
	id, kind        string
	name, arguments strings.Builder
}

func (f *functionCall) function() object {
	return object{"name": f.name.String(), "arguments": f.arguments.String()}
}

type toolCalls map[int]*functionCall

func (calls *toolCalls) get(c *streamCapture, index int) *functionCall {
	if call := (*calls)[index]; call != nil {
		return call
	}
	if !c.reserve(512) {
		return nil
	}
	if *calls == nil {
		*calls = make(toolCalls)
	}
	call := &functionCall{kind: "function"}
	(*calls)[index] = call
	return call
}

func (calls toolCalls) write(out object) {
	if len(calls) == 0 {
		return
	}
	items := make([]any, 0, len(calls))
	for _, index := range indexes(calls) {
		call := calls[index]
		items = append(items, object{"id": call.id, "type": call.kind, "function": call.function()})
	}
	out["tool_calls"] = items
}

type chatCapture struct {
	content, reasoning strings.Builder
	calls              toolCalls
	legacy             *functionCall
}

func (a *chatCapture) event(c *streamCapture, ev object) {
	choices, _ := ev["choices"].([]any)
	if len(choices) == 0 {
		return
	}
	choice, _ := choices[0].(object)
	delta, _ := choice["delta"].(object)
	c.append(&a.content, delta["content"])
	c.append(&a.reasoning, delta["reasoning_content"])
	if fn, ok := delta["function_call"].(object); ok {
		if a.legacy == nil {
			a.legacy = &functionCall{}
		}
		c.append(&a.legacy.name, fn["name"])
		c.append(&a.legacy.arguments, fn["arguments"])
	}
	tools, _ := delta["tool_calls"].([]any)
	for _, raw := range tools {
		tool, _ := raw.(object)
		call := a.calls.get(c, number(tool["index"]))
		if call == nil {
			continue
		}
		if id := text(tool["id"]); id != "" && c.reserve(len(id)) {
			call.id = id
		}
		if kind := text(tool["type"]); kind != "" && c.reserve(len(kind)) {
			call.kind = kind
		}
		fn, _ := tool["function"].(object)
		c.append(&call.name, fn["name"])
		c.append(&call.arguments, fn["arguments"])
	}
}

func (a *chatCapture) result() object {
	out := object{"role": "assistant", "content": a.content.String()}
	if a.reasoning.Len() > 0 {
		out["reasoning_content"] = a.reasoning.String()
	}
	if a.legacy != nil {
		out["function_call"] = a.legacy.function()
	}
	a.calls.write(out)
	return out
}
