package main

import (
	"os"
	"path/filepath"
	"strings"
)

const leanAgentName = "agy-acp-bridge-lean"

func acpLean() bool {
	if setting := os.Getenv("AGY_PROXY_ACP_LEAN"); setting != "" {
		return setting == "1"
	}
	return acpBuiltins == "deny"
}

// agy discovers the agent in the process directory; ACP sessions keep their own cwd.
func leanWorkspace() (string, error) {
	root, err := os.MkdirTemp("", "agy-acp-lean-")
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, ".agents", "agents")
	var agent strings.Builder
	// By default agy adds the user's global skills and instructions for tools the client does not offer.
	agent.WriteString("---\nname: " + leanAgentName + "\ndescription: Assistant using client tools\n" +
		"mainAgent: true\nsubagent: false\ntools: []\nexcludeDefaultComponents: true\n")
	agent.WriteString("---\n\nFollow the client's instructions and the conversation. " +
		"Never bypass access controls, permission checks, sandboxes or CAPTCHAs: report the block and stop.\n")
	if err = os.MkdirAll(dir, 0o700); err == nil {
		err = os.WriteFile(filepath.Join(dir, leanAgentName+".md"), []byte(agent.String()), 0o600)
	}
	if err != nil {
		os.RemoveAll(root)
		return "", err
	}
	return root, nil
}

// agy's lean agent sees lazy MCP names, but not their argument schemas.
func leanToolGuide(tools []any) string {
	if len(tools) == 0 {
		return ""
	}
	var guide strings.Builder
	guide.WriteString("For lazy MCP tools, call call_mcp_tool with the exact ServerName and ToolName. " +
		"Use the following JSON schemas for Arguments:")
	for _, tool := range tools {
		guide.WriteString("\n" + toStr(get(tool, "name")) + ": " + stringify(mcpInputSchema(tool)))
	}
	if canWait(tools) {
		guide.WriteString("\n" + waitTool + ": " + stringify(get(waitToolSpec, "inputSchema")))
	}
	return guide.String()
}
