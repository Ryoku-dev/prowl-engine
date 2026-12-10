package mcp

import sdk "github.com/modelcontextprotocol/go-sdk/mcp"

// leanTool keeps argument schemas precise without advertising the same large
// response structures on every tool. Responses retain typed Go contracts and
// structuredContent; agents discover their fields in the returned data.
func leanTool(tool *sdk.Tool) *sdk.Tool {
	tool.OutputSchema = map[string]any{"type": "object"}
	return tool
}
