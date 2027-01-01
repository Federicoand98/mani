package app

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Federicoand98/mani/core"
	"github.com/Federicoand98/mani/session"
)

// follow runs alpha.yaml, denying every request, and returns the last snapshot
// of each delegation, in the order they began.
func (d *delegation) follow(onEvent func(Event, context.CancelFunc)) (last []DelegationPayload) {
	d.t.Helper()
	ctx, cancel := context.WithTimeout(d.t.Context(), 30*time.Second)
	defer cancel()
	at := map[string]int{}
	for ev := range d.build("alpha.yaml").Execute(ctx, "the question") {
		if onEvent != nil {
			onEvent(ev, cancel)
		}
		switch p := ev.Payload.(type) {
		case PermissionRequestPayload:
			p.Respond <- Deny
		case DelegationPayload:
			i, seen := at[p.ID]
			if !seen {
				i = len(last)
				at[p.ID] = i
				last = append(last, p)
				if p.Status != session.DelegationRunning || len(p.Tools) != 0 {
					d.t.Errorf("first snapshot = %+v, want a delegation that begins", p)
				}
			}
			last[i] = p
		}
	}
	return last
}

func TestDelegation_FollowsTheWorkOfTheCalledAgents(t *testing.T) {
	spyTool(t, "test_ok", core.RiskNone, nil)
	spyTool(t, "test_leak", core.RiskNone, func(context.Context) (string, error) { return "sk-SECRET", nil })
	spyTool(t, "test_risky", core.RiskWrite, nil)
	spyTool(t, "test_hang", core.RiskNone, func(ctx context.Context) (string, error) { <-ctx.Done(); return "", context.Canceled })

	tests := []struct {
		name   string
		files  map[string]string
		script map[string][]turn
		want   []DelegationPayload
	}{
		{
			name: "tools, a refused one and the tokens",
			files: map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
				"beta.yaml":  agentFile("beta", can("test_ok, test_risky"), "policy: {tools: {test_risky: deny}}\n"),
			},
			script: map[string][]turn{
				"alpha": {delegateTo("beta", "look")},
				"beta":  {use("test_ok", map[string]any{"path": "a.txt"}).costing(3), use("test_risky", nil).costing(4), say("all good").costing(5)},
			},
			want: []DelegationPayload{{Answer: "all good", Delegation: session.Delegation{
				Agent: "beta", Task: "look", Status: session.DelegationDone, InputTokens: 12,
				Tools: []session.DelegationTool{
					{Name: "test_ok", Arg: "a.txt", Status: session.DelegationDone},
					{Name: "test_risky", Status: session.DelegationBlocked},
				}}}},
		},
		{
			name: "an agent further down is part of the same delegation",
			files: map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
				"beta.yaml":  agentFile("beta", can("delegate", "gamma")),
				"gamma.yaml": agentFile("gamma", can("test_ok")),
			},
			script: map[string][]turn{
				"alpha": {delegateTo("beta", "look")},
				"beta":  {delegateTo("gamma", "look closer").costing(1)},
				"gamma": {use("test_ok", nil).costing(10)},
			},
			want: []DelegationPayload{{Answer: "beta done", Delegation: session.Delegation{
				Agent: "beta", Task: "look", Status: session.DelegationDone, InputTokens: 11,
				Tools: []session.DelegationTool{
					{Name: "delegate", Arg: "look closer", Status: session.DelegationDone},
					{Name: "test_ok", Agent: "gamma", Status: session.DelegationDone},
				}}}},
		},
		{
			name: "two at once stay apart, and one that fails says so",
			files: map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta", "gamma")),
				"beta.yaml":  agentFile("beta", can("test_ok")),
				"gamma.yaml": agentFile("gamma", can("test_ok"), limits("max_iterations: 1")),
			},
			script: map[string][]turn{
				"alpha": {{calls: append(delegateTo("beta", "one").calls, delegateTo("gamma", "two").calls...)}},
				"gamma": {use("test_ok", nil)},
			},
			want: []DelegationPayload{
				{Answer: "beta done", Delegation: session.Delegation{Agent: "beta", Task: "one", Status: session.DelegationDone, Tools: []session.DelegationTool{}}},
				{Answer: "max iterations", Delegation: session.Delegation{Agent: "gamma", Task: "two", Status: session.DelegationError,
					Tools: []session.DelegationTool{{Name: "test_ok", Status: session.DelegationDone}}}},
			},
		},
		{
			name: "a tool cut off by a limit is not a refused one",
			files: map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
				"beta.yaml":  agentFile("beta", can("test_hang"), limits("max_duration: 300ms")),
			},
			script: map[string][]turn{"alpha": {delegateTo("beta", "wait")}, "beta": {use("test_hang", nil)}},
			want: []DelegationPayload{{Answer: "max_duration", Delegation: session.Delegation{
				Agent: "beta", Task: "wait", Status: session.DelegationError,
				Tools: []session.DelegationTool{{Name: "test_hang", Status: session.DelegationCancelled}}}}},
		},
		{
			name: "a refusal is one also when it is the last thing that happens",
			files: map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
				"beta.yaml":  agentFile("beta", can("test_hang, test_risky"), "policy: {tools: {test_risky: deny}}\n", limits("max_duration: 300ms")),
			},
			script: map[string][]turn{
				"alpha": {delegateTo("beta", "both")},
				"beta":  {{calls: append(use("test_risky", nil).calls, use("test_hang", nil).calls...)}},
			},
			want: []DelegationPayload{{Answer: "max_duration", Delegation: session.Delegation{
				Agent: "beta", Task: "both", Status: session.DelegationError,
				Tools: []session.DelegationTool{
					{Name: "test_risky", Status: session.DelegationBlocked},
					{Name: "test_hang", Status: session.DelegationCancelled},
				}}}},
		},
		{
			name: "the answer is the masked one",
			files: map[string]string{
				"alpha.yaml": agentFile("alpha", can("delegate", "beta"), "policy: {redact: [{ pattern: 'sk-[A-Z]+', with: '[hidden]' }]}\n"),
				"beta.yaml":  agentFile("beta"),
			},
			script: map[string][]turn{"alpha": {delegateTo("beta", "tell")}, "beta": {say("it is sk-SECRET")}},
			want: []DelegationPayload{{Answer: "it is [hidden]", Delegation: session.Delegation{
				Agent: "beta", Task: "tell", Status: session.DelegationDone, Tools: []session.DelegationTool{}}}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := newDelegation(t, tt.files, tt.script).follow(nil)
			if len(got) != len(tt.want) {
				t.Fatalf("%d delegations, want %d: %+v", len(got), len(tt.want), got)
			}
			for _, want := range tt.want {
				found := false
				for _, g := range got {
					if g.Agent != want.Agent {
						continue
					}
					found = true
					if g.ID == "" || !strings.Contains(g.Answer, want.Answer) || !reflect.DeepEqual(g.Delegation, want.Delegation) {
						t.Errorf("got  %+v\nwant %+v", g, want)
					}
				}
				if !found {
					t.Errorf("no delegation to %s in %+v", want.Agent, got)
				}
			}
		})
	}
}

func TestDelegation_AStoppedRunCancelsIt(t *testing.T) {
	spyTool(t, "test_wait", core.RiskNone, func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() })
	d := newDelegation(t, map[string]string{
		"alpha.yaml": agentFile("alpha", can("delegate", "beta")),
		"beta.yaml":  agentFile("beta", can("test_wait")),
	}, map[string][]turn{"alpha": {delegateTo("beta", "x")}, "beta": {use("test_wait", nil)}})
	got := d.follow(func(ev Event, stop context.CancelFunc) {
		if p, ok := ev.Payload.(DelegationPayload); ok && len(p.Tools) > 0 {
			stop()
		}
	})
	if len(got) != 1 || got[0].Status != session.DelegationCancelled || got[0].Tools[0].Status != session.DelegationCancelled {
		t.Errorf("after a stop: %+v, want the delegation and its tool cancelled", got)
	}
}
