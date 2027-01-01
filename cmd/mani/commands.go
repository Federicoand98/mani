package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"

	"github.com/Federicoand98/mani/app"
	"github.com/Federicoand98/mani/internal/templates"
	"github.com/Federicoand98/mani/journal"
	"github.com/Federicoand98/mani/journal/sqlite"
	"github.com/Federicoand98/mani/manifest"
)

type command struct {
	name    string
	summary string
	run     func(ctx context.Context, args []string) error
}

var commands = []command{
	{"run", "run an agent or a flow (single task, trigger daemon, or a flow file)", runFromManifest},
	{"batch", "run an agent over a JSONL file of tasks", runBatch},
	{"serve", "expose an agent over HTTP/websocket", runServer},
	{"web", "open the browser console for the agents of a folder", runWeb},
	{"init", "scaffold a new agent manifest in the current directory", runInit},
	{"validate", "check a manifest or a flow without running it", runValidate},
	{"runs", "list or inspect past runs from the journal", runRuns},
	{"tui", "start the interactive terminal chat", runTUICommand},
	{"mcp", "start the agent as an MCP server over stdio", runMCP},
}

func lookupCommand(name string) (command, bool) {
	for _, cmd := range commands {
		if cmd.name == name {
			return cmd, true
		}
	}
	return command{}, false
}

func usage(w io.Writer) {
	fmt.Fprintf(w, `mani - a declarative agent runtime

Usage:
  mani [command] [flags]
  mani						start the interactive terminal chat

Commands:
`)

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for _, c := range commands {
		fmt.Fprintf(tw, "  %s\t%s\n", c.name, c.summary)
	}
	tw.Flush()

	fmt.Fprint(w, `
Flags:
  -h, --help                show this help
  -v, --version             show the version

Run "mani <command> --help" for the flags of a single command.
`)
}

// commands
//

func runInit(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("init", flag.ExitOnError)
	var list strings.Builder
	for _, t := range templates.List() {
		fmt.Fprintf(&list, "\n  %-11s %s", t.Name, t.About)
	}
	tmpl := fs.String("template", "agent", "template to scaffold:"+list.String())
	out := fs.String("o", "agent.yaml", "output file")
	force := fs.Bool("force", false, "overwrite the output file if it already exists")
	_ = fs.Parse(args)

	tp, ok := templates.Get(*tmpl)
	if !ok {
		return usagef("unknown template %q (available: %s)", *tmpl, strings.Join(templates.Names(), ", "))
	}
	data := []byte(tp.Text)

	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if *force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(*out, flags, 0o644)
	if err != nil {
		if os.IsExist(err) {
			return usagef("%s already exists (use --force to overwrite)", *out)
		}
		return err
	}
	defer f.Close()

	if _, err := f.Write(data); err != nil {
		return err
	}

	abs, _ := filepath.Abs(*out)
	fmt.Printf("created %s\n\nnext:\n  mani validate --config %s\n  mani run --config %s --task \"hello\"\n",
		abs, *out, *out)
	return nil
}

func runValidate(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	configPath := fs.String("config", "", "path to the YAML manifest or flow")
	var sets stringList
	fs.Var(&sets, "set", "flow only: a parameter value, name=value (repeatable)")
	_ = fs.Parse(args)

	if *configPath == "" {
		return usagef("--config is required")
	}

	if isFlow, err := manifest.IsFlowFile(*configPath); err != nil {
		return usagef("%v", err)
	} else if isFlow {
		set, err := parseSet(sets)
		if err != nil {
			return usagef("%v", err)
		}
		f, err := manifest.LoadFlow(*configPath, set)
		if err != nil {
			return usagef("%v", err)
		}
		printFlow(os.Stdout, *configPath, f)
		return nil
	} else if len(sets) > 0 {
		return usagef("--set is for flows: a manifest takes its values from ${VAR}")
	}

	data, err := os.ReadFile(*configPath)
	if err != nil {
		return usagef("%v", err)
	}
	// Every problem, not just the first: fixing one at a time is a loop of runs.
	spec, problems := manifest.CheckFile(data, *configPath)
	if len(problems) > 0 {
		var b strings.Builder
		fmt.Fprintf(&b, "%s: %d problem", *configPath, len(problems))
		if len(problems) > 1 {
			b.WriteString("s")
		}
		for _, p := range problems {
			if p.Line > 0 {
				fmt.Fprintf(&b, "\n  line %d: %s", p.Line, p.Message)
			} else {
				fmt.Fprintf(&b, "\n  %s", p.Message)
			}
		}
		return usagef("%s", b.String())
	}

	fmt.Printf("%s: ok\n", *configPath)
	fmt.Printf("  identity:     %s (%s / %s)\n", spec.Identity.Name, spec.Identity.Provider, spec.Identity.Model)
	fmt.Printf("  tools:        %d\n", len(spec.Capabilities.Tools))
	fmt.Printf("  subagents:    %d\n", len(spec.Capabilities.Subagents))
	fmt.Printf("  triggers:     %d\n", len(spec.Run.Triggers))
	if spec.Output.Schema.Type != "" {
		fmt.Printf("  output:       structured\n")
	}

	for _, w := range spec.Warnings() {
		fmt.Fprintf(os.Stderr, " warning: %s\n", w)
	}

	return nil
}

func runRuns(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("runs", flag.ExitOnError)
	configPath := fs.String("config", "", "path to the YAML manifest")
	path := fs.String("path", "", "journal location: a JSONL directory or a SQLite file (overrides the manifest)")
	limit := fs.Int("limit", 20, "maximum number of runs to list")
	status := fs.String("status", "", "filter by run status (ok, error, cancelled)")
	since := fs.String("since", "", "filter by runs since the given duration (e.g. 1h, 30m)")
	asJSON := fs.Bool("json", false, "output as JSON instead of table")
	_ = fs.Parse(args)

	j, err := openJournal(*configPath, *path)
	if err != nil {
		return err
	}
	defer j.Close()

	if id := fs.Arg(0); id != "" {
		full, err := resolveRunID(j, id)
		if err != nil {
			return err
		}
		rec, err := j.Get(full)
		if err != nil {
			return fmt.Errorf("run %s: %w", id, err)
		}
		return printRun(os.Stdout, rec, *asJSON)
	}

	f := journal.ListFilter{Limit: *limit, Status: *status}
	if *since != "" {
		d, err := time.ParseDuration(*since)
		if err != nil {
			return usagef("--since: %v", err)
		}
		f.Since = time.Now().Add(-d)
	}

	metas, err := j.List(f)
	if err != nil {
		return err
	}

	return printRuns(os.Stdout, metas, *asJSON)
}

func openJournal(configPath, dir string) (journal.Journal, error) {
	if dir != "" {
		if st, err := os.Stat(dir); err == nil && !st.IsDir() {
			return sqlite.New(dir, 0)
		}
		return journal.NewJSONL(dir)
	}

	if configPath == "" {
		return nil, usagef("--config or --path is required")
	}

	spec, err := manifest.Load(configPath)
	if err != nil {
		return nil, usagef("%v", err)
	}

	j, ok := app.OpenJournalReader(spec)
	if !ok {
		return nil, usagef("journal not enabled in the manifest (set observability.journal.path)")
	}

	return j, nil
}

func printRuns(w io.Writer, metas []journal.RunMeta, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(metas)
	}

	if len(metas) == 0 {
		fmt.Fprintln(w, "no runs found")
		return nil
	}

	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tSTATUS\tSTARTED\tDURATION\tTOKENS\tTOOLS\tBLOCKED")

	for _, m := range metas {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d/%d\t%d\t%d\n",
			m.ID,
			statusOrRunning(m),
			m.StartedAt.Local().Format("2006-01-02 15:04:05"),
			duration(m.StartedAt, m.EndedAt),
			m.Summary.InTokens, m.Summary.OutTokens,
			m.Summary.ToolCalls,
			m.Summary.Blocked,
		)
	}
	return tw.Flush()
}

func statusOrRunning(m journal.RunMeta) string {
	if m.Status == "" {
		return "running"
	}
	return m.Status
}

func duration(start, end time.Time) string {
	if end.IsZero() {
		return "-"
	}
	return end.Sub(start).Round(100 * time.Millisecond).String()
}

func printRun(w io.Writer, rec journal.RunRecord, asJSON bool) error {
	if asJSON {
		return json.NewEncoder(w).Encode(rec)
	}

	fmt.Fprintf(w, "run %s  %s  %s → %s (%s)\n",
		rec.ID, statusOrRunning(rec.Meta()),
		rec.StartedAt.Local().Format("2006-01-02 15:04:05"),
		endClock(rec.EndedAt), duration(rec.StartedAt, rec.EndedAt))

	fmt.Fprintf(w, "source: %s   tokens: %d in / %d out   tools: %d   blocked: %d   masked: %d\n\n",
		rec.Source, rec.Summary.InTokens, rec.Summary.OutTokens,
		rec.Summary.ToolCalls, rec.Summary.Blocked, rec.Summary.Masked)

	if rec.Agent.Name != "" {
		fmt.Fprintf(w, "agent:  %s (%s, %s / %s)\n", rec.Agent.Name, rec.Agent.Manifest, rec.Agent.Provider, rec.Agent.Model)
	}
	if rec.Task != "" {
		fmt.Fprintf(w, "task:   %s\n", truncate(oneLine(rec.Task), 200))
	}
	if rec.Agent.Name != "" || rec.Task != "" {
		fmt.Fprintln(w)
	}

	for _, ev := range rec.Events {
		fmt.Fprintf(w, "%s  %s%-14s %s%s\n",
			ev.At.Local().Format("15:04:05.0"),
			indent(ev.Depth),
			ev.Kind,
			who(ev),
			describe(ev))
	}

	if rec.Results != nil {
		b, _ := json.Marshal(rec.Results)
		fmt.Fprintf(w, "\nresult %s\n", truncate(string(b), 120))
	}
	if rec.Answer != "" {
		fmt.Fprintf(w, "\nanswer %s\n", truncate(oneLine(rec.Answer), 200))
	}
	if rec.Error != "" {
		fmt.Fprintf(w, "\nerror  %s\n", rec.Error)
	}

	return nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func endClock(t time.Time) string {
	if t.IsZero() {
		return "…"
	}
	return t.Local().Format("15:04:05")
}

func indent(depth int) string {
	if depth <= 0 {
		return ""
	}
	return strings.Repeat("   ", depth-1) + "|- "
}

// who names the subagent an event is of; nothing for the agent of the run,
// which the header names, and in journals written before events said it.
func who(ev journal.RunEvent) string {
	agent, caller := str(ev.Data, journal.DataAgent), str(ev.Data, journal.DataCaller)
	switch {
	case ev.Depth == 0:
		return ""
	case agent != "":
		return "[" + agent + "] "
	case caller != "":
		return "[subagent of " + caller + "] "
	}
	return ""
}

func describe(ev journal.RunEvent) string {
	switch ev.Kind {
	case journal.EvRunStart:
		return str(ev.Data, "source")
	case journal.EvLLMCall:
		return fmt.Sprintf("messages=%d tools=%d", num(ev.Data, "messages"), num(ev.Data, "tools"))
	case journal.EvLLMReponse:
		return fmt.Sprintf("stop=%s in=%d out=%d",
			str(ev.Data, "stop_reason"), num(ev.Data, "in_tokens"), num(ev.Data, "out_tokens"))
	case journal.EvToolCall:
		return fmt.Sprintf("%-10s %s", str(ev.Data, "tool"), truncate(compact(ev.Data["input"]), 90))
	case journal.EvToolResult:
		outcome := "ok"
		if b, _ := ev.Data["is_error"].(bool); b {
			outcome = "ERROR"
		}
		return fmt.Sprintf("%-10s %s  %d bytes", str(ev.Data, "tool"), outcome, num(ev.Data, "result_len"))
	case journal.EvGuardrail:
		return fmt.Sprintf("%-10s %s  %q", str(ev.Data, "tool"), str(ev.Data, "action"), str(ev.Data, "label"))
	case journal.EvPermission:
		return fmt.Sprintf("%-10s %s", str(ev.Data, "tool"), str(ev.Data, "decision"))
	case journal.EvRunEnd:
		return str(ev.Data, "status")
	}
	return compact(ev.Data)
}

func str(d map[string]any, k string) string {
	s, _ := d[k].(string)
	return s
}

func num(d map[string]any, k string) int {
	switch v := d[k].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		n, _ := v.Int64()
		return int(n)
	}
	return 0
}

func compact(v any) string {
	if v == nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return fmt.Sprint(v)
	}
	return string(b)
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "…"
}

func resolveRunID(j journal.Journal, prefix string) (string, error) {
	if _, err := j.Get(prefix); err == nil {
		return prefix, nil // id completo
	}

	metas, err := j.List(journal.ListFilter{})
	if err != nil {
		return "", err
	}

	var hits []string
	for _, m := range metas {
		if strings.HasPrefix(m.ID, prefix) {
			hits = append(hits, m.ID)
		}
	}

	switch len(hits) {
	case 0:
		return "", fmt.Errorf("no run matches %q", prefix)
	case 1:
		return hits[0], nil
	default:
		return "", fmt.Errorf("%q is ambiguous: %s", prefix, strings.Join(hits, ", "))
	}
}

func printFlow(w io.Writer, path string, f manifest.Flow) {
	fmt.Fprintf(w, "%s: ok\n  %s — %s\n", path, f.Flow, f.About)
	if f.Input != "" {
		fmt.Fprintf(w, "  input: %s (--in)\n", f.Input)
	}
	if len(f.Params) > 0 {
		fmt.Fprintf(w, "  params:\n")
		for _, p := range f.Params {
			value, origin := p.Value, p.Origin
			if origin == "" {
				value, origin = "(not set)", "required"
			}
			fmt.Fprintf(w, "    %-14s %-16s %-9s %s\n", p.Name, value, origin, p.About)
		}
	}
	for i, st := range f.Steps {
		what := "agent " + st.Agent
		if st.Agent == "" {
			what = "run " + argv(st.Run)
		}
		switch {
		case st.ForEach.Set():
			what += ", for each record of " + st.ForEach.First()
		case st.FromAll.Set():
			what += ", on all the records of " + joinNames(st.FromAll.Names)
		}
		if len(st.Where) > 0 {
			what += " where " + st.Where.String()
		}
		if st.ForEach.Set() && st.Jobs > 1 {
			what += fmt.Sprintf(" (%d at a time)", st.Jobs)
		}
		fmt.Fprintf(w, "  %d. %-18s %s\n%s%s\n", i+1, st.Step, what, strings.Repeat(" ", 24), st.Does)
	}
	fmt.Fprintf(w, "  result: %s\n", f.Result)
	if f.Limits.Tokens > 0 {
		fmt.Fprintf(w, "  limits: %d tokens for the whole flow\n", f.Limits.Tokens)
	}
}

// joinNames reads a list aloud: "a", "a and b", "a, b and c".
func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return ""
	case 1:
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}
