package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool"
)

type depthKey struct{}

func depthFrom(ctx context.Context) int {
	d, _ := ctx.Value(depthKey{}).(int)
	return d
}

func withDepth(ctx context.Context, d int) context.Context {
	return context.WithValue(ctx, depthKey{}, d)
}

func RegisterSubagents(rt *Runtime, maxDepth int) {
	rt.WithTool(newDelegateTool(rt, maxDepth))
}

func registerSubagentsFromSpec(rt *Runtime, specs []manifest.SubagentSpec, maxDepth int, deps ToolDeps) {
	if len(specs) == 0 {
		RegisterSubagents(rt, maxDepth)
		return
	}

	rt.subagents = make(map[string]manifest.SubagentSpec, len(specs))
	for _, spec := range specs {
		rt.subagents[spec.Name] = spec
	}

	rt.WithTool(newNamedDelegateTool(rt, maxDepth, specs))
}

func newDelegateTool(rt *Runtime, maxDepth int) tool.Tool {
	schema := tool.ToolSchema{
		Name: "delegate",
		Description: "Delegates a sub-task to a sub-agent with fresh memory and the same tools. " +
			"Use it to isolate focused work (research, a narrow edit) without bloating your context. " +
			"'task' is what to do; 'instructions' (optional) is the sub-agent's system prompt. " +
			"Returns the final response from the sub-agent.",
		InputSchema: tool.InputSchema{
			Type: "object",
			Properties: map[string]tool.PropertySchema{
				"task":         {Type: "string", Description: "The sub-task to be performed by the sub-agent."},
				"instructions": {Type: "string", Description: "The sub-agent's system prompt (optional)."},
			},
			Required: []string{"task"},
		},
	}

	tool := tool.New(schema, core.RiskNone, func(ctx context.Context, input map[string]any) (string, error) {
		depth := depthFrom(ctx)

		if depth >= maxDepth {
			return "", fmt.Errorf("delegate: max depth reached (%d), no further delegation.", maxDepth)
		}

		task, _ := input["task"].(string)
		if task == "" {
			return "", fmt.Errorf("delegate: task is required.")
		}

		instructions, _ := input["instructions"].(string)

		child := rt.spawnChild()
		mem := core.NewInMemory()

		if instructions != "" {
			mem.Add(core.Message{
				Role:    core.RoleSystem,
				Content: []core.ContentBlock{core.TextBlock{Text: instructions}},
			})
		}

		childCtx := withDepth(ctx, depth+1)
		childCtx = scopedChildContext(childCtx, mem, rt.ModelName())

		res, err := child.Run(childCtx, mem, task, nil)
		if err != nil {
			return "", fmt.Errorf("delegate: sub-agent error: %w", err)
		}

		return res.Text, nil
	})

	return tool
}

// newNamedDelegateTool delegates to the subagents declared in the manifest. The model
// learns who they are from the schema alone: names in the enum, purpose in the description.
func newNamedDelegateTool(rt *Runtime, maxDepth int, specs []manifest.SubagentSpec) tool.Tool {
	names := make([]string, 0, len(specs))
	for _, spec := range specs {
		names = append(names, spec.Name)
	}

	schema := tool.ToolSchema{
		Name:        "delegate",
		Description: namedDelegateDescription(specs),
		InputSchema: tool.InputSchema{
			Type: "object",
			Properties: map[string]tool.PropertySchema{
				"task":  {Type: "string", Description: "The sub-task to be performed by the sub-agent."},
				"agent": {Type: "string", Description: "The name of the sub-agent to delegate to.", Enum: &tool.EnumValues{Values: names}},
			},
			Required: []string{"agent", "task"},
		},
	}

	tool := tool.New(schema, core.RiskNone, func(ctx context.Context, input map[string]any) (string, error) {
		depth := depthFrom(ctx)

		if depth >= maxDepth {
			return "", fmt.Errorf("delegate: max depth reached (%d), no further delegation.", maxDepth)
		}

		name, _ := input["agent"].(string)
		task, _ := input["task"].(string)
		if task == "" || name == "" {
			return "", fmt.Errorf("delegate: task and agent are required.")
		}

		child, spec, err := rt.spawnNamed(name)
		if err != nil {
			return "", fmt.Errorf("delegate: %w", err)
		}

		mem := core.NewInMemory()

		if spec.Prompt != "" {
			mem.Add(core.Message{
				Role:    core.RoleSystem,
				Content: []core.ContentBlock{core.TextBlock{Text: spec.Prompt}},
			})
		}

		childCtx := withDepth(ctx, depth+1)
		childCtx = scopedChildContext(childCtx, mem, spec.Model)

		res, err := child.Run(childCtx, mem, task, nil)
		if err != nil {
			return "", fmt.Errorf("delegate: sub-agent error: %w", err)
		}

		return res.Text, nil
	})

	return tool
}

// namedDelegateDescription lists one subagent per line; a description written over
// several lines in the YAML is folded, so it cannot break the list.
func namedDelegateDescription(specs []manifest.SubagentSpec) string {
	var b strings.Builder
	b.WriteString("Delegates a sub-task to one of the sub-agents listed below and returns its final response. " +
		"The sub-agent starts with fresh memory and does not see this conversation: " +
		"put everything it needs in 'task'.\nSub-agents:")
	for _, spec := range specs {
		fmt.Fprintf(&b, "\n- %s: %s", spec.Name, strings.Join(strings.Fields(spec.Description), " "))
	}
	return b.String()
}

func lastAssistantText(mem *core.InMemory) string {
	msgs := mem.Messages()

	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == core.RoleAssistant {
			continue
		}

		for _, b := range msgs[i].Content {
			if tb, ok := b.(core.TextBlock); ok {
				return tb.Text
			}
		}
	}

	return "(subagent: no text response)"
}
