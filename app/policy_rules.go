package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/manifest"
)

type denyRule struct {
	tool  string
	re    *regexp.Regexp
	label string
}

type maskRule struct {
	re   *regexp.Regexp
	with string
}

func RegisterPolicyRules(rt *Runtime, spec manifest.PolicySpec) {
	var deny []denyRule
	for _, r := range spec.Rules {
		if r.Action != "" && r.Action != "deny" {
			continue // slot per azioni future (warn, ask): oggi solo deny
		}
		label := r.Label
		if label == "" {
			label = r.Pattern
		}
		deny = append(deny, denyRule{tool: r.Tool, re: regexp.MustCompile(r.Pattern), label: label})
	}

	var mask []maskRule
	for _, m := range spec.Redact {
		mask = append(mask, maskRule{re: regexp.MustCompile(m.Pattern), with: m.With})
	}

	rt.mask = mask

	if len(deny) > 0 {
		denyHook := func(ctx context.Context, p *core.PreToolUsePayload) error {
			in := serializeInput(p.Input)
			for _, d := range deny {
				named := d.tool == p.ToolName || d.tool == oldDeleteName && p.ToolName == "delete"
				if named && d.re.MatchString(in) {
					rt.recordGovernance(ctx, "deny", p.ToolName, d.label)
					return fmt.Errorf("guardrail: command blocked (%s)", d.label)
				}
			}
			return nil
		}
		rt.govern(phaseDecide, func(a *core.Agent) { a.Hooks().OnPreToolUse(denyHook) })
	}

	if len(mask) > 0 {
		maskHook := func(ctx context.Context, p *core.PostToolUsePayload) error {
			masked := false
			p.Result, masked = applyMask(mask, p.Result)
			if masked {
				rt.recordGovernance(ctx, "mask", p.ToolName, "")
			}

			return nil
		}
		rt.govern(phaseMask, func(a *core.Agent) { a.Hooks().OnPostToolUse(maskHook) })
	}
}

func applyMask(mask []maskRule, text string) (_ string, masked bool) {
	for _, m := range mask {
		if m.re.MatchString(text) {
			text, masked = m.re.ReplaceAllString(text, m.with), true
		}
	}
	return text, masked
}

// redact applies policy.redact, the callers' first, to a text that is not the
// result of a tool: those have their hook.
func (r *Runtime) redact(text string) string {
	if r.caller != nil {
		text = r.caller.redact(text)
	}
	text, _ = applyMask(r.mask, text)
	return text
}

func RegisterNetworkPolicy(rt *Runtime, spec manifest.NetworkSpec) {
	if len(spec.Allow) == 0 && len(spec.Deny) == 0 {
		return
	}

	hook := func(ctx context.Context, toolName string, level core.RiskLevel, input map[string]any) error {
		if level != core.RiskNetwork {
			return nil
		}

		// A hosted MCP server's tools reach only that server: check its host,
		// whatever the input (it rarely has a url).
		host, ok := rt.toolHost[toolName]
		if !ok {
			raw, _ := input["url"].(string)
			if raw == "" {
				return fmt.Errorf("[network policy]: tool %q has risk 'network' but no 'url' input to check", toolName)
			}

			u, err := url.Parse(raw)
			if err != nil {
				return fmt.Errorf("[network policy]: invalid url %q: %w", raw, err)
			}

			host = strings.ToLower(u.Hostname())
		}

		for _, p := range spec.Deny {
			if manifest.MatchHost(p, host) {
				return fmt.Errorf("[network policy]: host %q is denied", host)
			}
		}

		if len(spec.Allow) == 0 {
			return nil
		}

		for _, p := range spec.Allow {
			if manifest.MatchHost(p, host) {
				return nil
			}
		}

		return fmt.Errorf("[network policy]: host %q is not in policy.network.allow", host)
	}
	rt.networks = append(rt.networks, spec)
	rt.govern(phaseNetwork, func(a *core.Agent) { a.AddPreToolUseHook(hook) })
}

func serializeInput(in map[string]any) string {
	b, _ := json.Marshal(in)
	return string(b)
}

// hostAllowedFunc allows a host when every one of specs does.
func hostAllowedFunc(specs []manifest.NetworkSpec) func(string) bool {
	var checks []func(string) bool
	for _, spec := range specs {
		if f := networkAllows(spec); f != nil {
			checks = append(checks, f)
		}
	}
	if len(checks) == 0 {
		return nil
	}
	return func(host string) bool {
		for _, ok := range checks {
			if !ok(host) {
				return false
			}
		}
		return true
	}
}

func networkAllows(spec manifest.NetworkSpec) func(string) bool {
	if len(spec.Allow) == 0 && len(spec.Deny) == 0 {
		return nil
	}
	return func(host string) bool {
		host = strings.ToLower(host)
		for _, p := range spec.Deny {
			if manifest.MatchHost(p, host) {
				return false
			}
		}
		if len(spec.Allow) == 0 {
			return true
		}
		for _, p := range spec.Allow {
			if manifest.MatchHost(p, host) {
				return true
			}
		}
		return false
	}
}
