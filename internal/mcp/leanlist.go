package mcpserver

import (
	"context"
	"encoding/json"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// leanToolList shrinks what tools/list advertises; the schemas the server validates with stay as
// they are. Every tool list is read into the model's context, so its size is a running cost of
// every conversation:
//   - The output schema is left out. The model reads the text of the result, and a client that
//     wants the structured result still gets it with every call.
//   - An optional parameter is advertised as `{type: X}` instead of `anyOf: [{type: null}, {type: X}]`.
//     The server still accepts null for it.
func leanToolList(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		list, ok := res.(*mcp.ListToolsResult)
		if err != nil || method != "tools/list" || !ok {
			return res, err
		}
		lean := *list
		lean.Tools = make([]*mcp.Tool, len(list.Tools))
		for i, t := range list.Tools {
			c := *t
			c.OutputSchema = nil
			c.InputSchema = leanSchema(t.InputSchema)
			lean.Tools[i] = &c
		}
		return &lean, nil
	}
}

// leanSchema returns the schema without the null alternatives; when anything about the schema is
// unexpected it returns it unchanged.
func leanSchema(in any) any {
	if in == nil {
		return nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return in
	}
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return in
	}
	return dropNull(v)
}

func dropNull(v any) any {
	switch x := v.(type) {
	case map[string]any:
		if alt, ok := x["anyOf"].([]any); ok && len(alt) == 2 {
			for i, a := range alt {
				if isNullBranch(a) {
					if other, ok := alt[1-i].(map[string]any); ok {
						delete(x, "anyOf")
						for k, val := range other {
							if _, taken := x[k]; !taken {
								x[k] = val
							}
						}
					}
					break
				}
			}
		}
		for k, val := range x {
			x[k] = dropNull(val)
		}
		return x
	case []any:
		for i, val := range x {
			x[i] = dropNull(val)
		}
		return x
	}
	return v
}

func isNullBranch(v any) bool {
	m, ok := v.(map[string]any)
	return ok && len(m) == 1 && m["type"] == "null"
}
