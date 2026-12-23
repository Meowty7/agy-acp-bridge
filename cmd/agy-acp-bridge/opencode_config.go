package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"strings"
)

func printOpenCodeConfig(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("opencode-config", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	port := flags.Int("port", 8789, "local ACP bridge port")
	tokenPath := flags.String("token-file", tokenFile, "path to the local bridge token file")
	setDefault := flags.Bool("set-default", false, "include Gemini 4 Neon as the default model in the snippet")
	if err := flags.Parse(args); err == flag.ErrHelp {
		flags.SetOutput(out)
		flags.Usage()
		return nil
	} else if err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("opencode-config: unexpected argument %q", flags.Arg(0))
	}
	if *port < 1 || *port > 65535 {
		return fmt.Errorf("opencode-config: port must be between 1 and 65535")
	}
	if strings.TrimSpace(*tokenPath) == "" || strings.ContainsAny(*tokenPath, "}\r\n") {
		return fmt.Errorf("opencode-config: invalid token file path")
	}

	catalog := map[string]any{}
	for _, model := range []struct {
		id, name string
		context  int
		variants bool
	}{
		{"gemini-4-neon", "Gemini 4 Neon", 1000000, true},
		{"gemini-4-carbon", "Gemini 4 Carbon", 1000000, true},
		{"gemini-4-hydrogen", "Gemini 4 Hydrogen", 1000000, true},
		{"gemini-helium", "Gemini Helium", 1000000, true},
		{"claude-opus-5-5", "Claude Opus 5.5", 200000, true},
		{"claude-sonnet-5-5", "Claude Sonnet 5.5", 200000, true},
		{"gemini-pro-orchestrator", "Orchestrator (Carbon)", 1000000, false},
		{"gemini-pro-orchestrator-argon", "Orchestrator (Argon)", 1000000, false},
		{"gemini-pro-orchestrator-neon", "Orchestrator (Neon)", 1000000, false},
	} {
		capabilities := map[string]any{
			"tools": true, "input": []string{"text", "image"}, "output": []string{"text"},
		}
		entry := map[string]any{
			"name": model.name, "capabilities": capabilities,
			"limit": map[string]int{"context": model.context, "output": 65536},
		}
		if model.variants {
			entry["modelID"] = model.id + "-medium"
			var effort []string
			for _, level := range []string{"low", "medium", "high", "xhigh"} {
				if isModel(model.id + "-" + level) {
					effort = append(effort, level)
				}
			}
			capabilities["reasoning"] = map[string]any{"supported": true, "effort": effort}
		}
		catalog[model.id] = entry
	}
	config := map[string]any{
		"providers": map[string]any{"antigravity": map[string]any{
			"name":    "Antigravity",
			"package": "@opencode/ai/providers/openai-compatible",
			"settings": map[string]string{
				"baseURL": fmt.Sprintf("http://127.0.0.1:%d/v1", *port),
				"apiKey":  "{file:" + *tokenPath + "}",
			},
			"models": catalog,
		}},
	}
	if *setDefault {
		config["model"] = "antigravity/" + strings.TrimSuffix(defaultModel, "-medium")
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	return encoder.Encode(config)
}
