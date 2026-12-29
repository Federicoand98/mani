package manifest

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// capabilities.subagents[].agent (M8.5-4): an entry may cite another manifest
// instead of describing the subagent inline.

// citing is a manifest whose subagents are entries. The first entry starts at line 8.
func citing(entries string) string {
	return "identity:\n  name: lead\n  provider: ollama\n  model: m\ncapabilities:\n  tools: [delegate]\n  subagents:\n" + entries
}

// cited is a valid manifest, 5 lines long, with a name and a description.
func cited(name string) string {
	return "identity:\n  name: " + name + "\n  description: about " + name + "\n  provider: ollama\n  model: m\n"
}

// writeAgents writes files, given by slash-separated relative path, into a new directory.
func writeAgents(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The only test that names the new fields Agent and File: the others go
// through Check and Load alone.
func TestSubagentAgent_FieldsAfterCheckAndLoad(t *testing.T) {
	dir := writeAgents(t, map[string]string{
		"agents/lead.yaml":     citing("    - agent: ../shared/reviewer.yaml\n    - { name: inline, description: d, prompt: p }\n"),
		"shared/reviewer.yaml": cited("reviewer"),
	})
	agents := filepath.Join(dir, "agents")
	lead := filepath.Join(agents, "lead.yaml")
	data, err := os.ReadFile(lead)
	if err != nil {
		t.Fatal(err)
	}

	checked, ps := Check(data, agents)
	if len(ps) != 0 {
		t.Fatalf("Check: problems %+v, want none", ps)
	}
	loaded, err := Load(lead)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	for from, spec := range map[string]Spec{"Check": checked, "Load": loaded} {
		if len(spec.Capabilities.Subagents) != 2 {
			t.Fatalf("%s: subagents = %+v, want 2", from, spec.Capabilities.Subagents)
		}
		got, inline := spec.Capabilities.Subagents[0], spec.Capabilities.Subagents[1]
		if got.Agent != "../shared/reviewer.yaml" {
			t.Errorf("%s: Agent = %q, want the path as written", from, got.Agent)
		}
		if want := filepath.Join(dir, "shared", "reviewer.yaml"); got.File != want {
			t.Errorf("%s: File = %q, want %q", from, got.File, want)
		}
		if got.Name != "reviewer" || got.Description != "about reviewer" {
			t.Errorf("%s: name %q, description %q, want those of the file", from, got.Name, got.Description)
		}
		if inline.Name != "inline" || inline.Description != "d" || inline.Prompt != "p" || inline.Agent != "" {
			t.Errorf("%s: inline entry = %+v, want it as written", from, inline)
		}
	}
}

func TestSubagentAgent_NameAndDescription(t *testing.T) {
	t.Setenv("MANI_TEST_AGENTS", "agents")
	dir := writeAgents(t, map[string]string{
		"agents/reviewer.yaml": cited("reviewer"),
		"agents/bare.yaml":     "identity:\n  provider: ollama\n  model: m\n",
		// !include in the cited file is relative to the cited file.
		"agents/prompted.yaml": cited("prompted") + "  prompt: !include prompt.md\n",
		"agents/prompt.md":     "Be brief.\n",
	})
	for _, c := range []struct {
		name, entry, wantName, wantDesc string
	}{
		{"both from the file", "    - agent: agents/reviewer.yaml\n", "reviewer", "about reviewer"},
		{"dot-slash path", "    - agent: ./agents/reviewer.yaml\n", "reviewer", "about reviewer"},
		{"entry name wins", "    - { name: critic, agent: agents/reviewer.yaml }\n", "critic", "about reviewer"},
		{"entry description wins", "    - { description: mine, agent: agents/reviewer.yaml }\n", "reviewer", "mine"},
		{"entry gives what the file lacks", "    - { name: critic, description: mine, agent: agents/bare.yaml }\n", "critic", "mine"},
		{"an empty name is not a name", "    - { name: \"\", description: \"\", agent: agents/reviewer.yaml }\n", "reviewer", "about reviewer"},
		{"environment variable", "    - agent: ${MANI_TEST_AGENTS}/reviewer.yaml\n", "reviewer", "about reviewer"},
		{"include inside the cited file", "    - agent: agents/prompted.yaml\n", "prompted", "about prompted"},
	} {
		t.Run(c.name, func(t *testing.T) {
			spec, ps := Check([]byte(citing(c.entry)), dir)
			if len(ps) != 0 {
				t.Fatalf("problems %+v, want none", ps)
			}
			got := spec.Capabilities.Subagents[0]
			if got.Name != c.wantName || got.Description != c.wantDesc {
				t.Errorf("name %q, description %q, want %q, %q", got.Name, got.Description, c.wantName, c.wantDesc)
			}
		})
	}
}

// Problems on the entry itself, with a cited file that is fine.
func TestSubagentAgent_EntryProblems(t *testing.T) {
	dir := writeAgents(t, map[string]string{
		"reviewer.yaml": cited("reviewer"),
		"noname.yaml":   "identity:\n  description: d\n  provider: ollama\n  model: m\n",
		"nodesc.yaml":   "identity:\n  name: nodesc\n  provider: ollama\n  model: m\n",
	})
	type want struct {
		path string
		line int
		text string
	}
	for _, c := range []struct {
		name string
		src  string
		want []want
	}{
		{"name missing in both", citing("    - agent: noname.yaml\n"),
			[]want{{"capabilities.subagents[0]", 8, "name"}}},
		{"description missing in both", citing("    - agent: nodesc.yaml\n"),
			[]want{{"capabilities.subagents[0]", 8, "description"}}},
		{"same file twice", citing("    - agent: reviewer.yaml\n    - agent: reviewer.yaml\n"),
			[]want{{"capabilities.subagents[1].name", 9, "reviewer"}}},
		{"file name equal to an inline name", citing("    - { name: reviewer, description: d }\n    - agent: reviewer.yaml\n"),
			[]want{{"capabilities.subagents[1].name", 9, "reviewer"}}},
		{"same file under two names", citing("    - agent: reviewer.yaml\n    - { name: other, agent: reviewer.yaml }\n"), nil},
		{"prompt, model and tools", citing("    - agent: reviewer.yaml\n      prompt: Do it.\n      model: big\n      tools: [read]\n"),
			[]want{
				{"capabilities.subagents[0].prompt", 9, "prompt"},
				{"capabilities.subagents[0].model", 10, "model"},
				{"capabilities.subagents[0].tools", 11, "tools"},
			}},
		{"delegate not declared", strings.Replace(citing("    - agent: reviewer.yaml\n"), "[delegate]", "[read]", 1),
			[]want{{"capabilities.subagents", 7, "delegate"}}},
		// Guard: strictness must survive a custom decoder of the entry.
		{"typo of agent", citing("    - name: x\n      description: d\n      agnt: reviewer.yaml\n"),
			[]want{{"", 10, "agnt"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, ps := Check([]byte(c.src), dir)
			if len(ps) != len(c.want) {
				t.Fatalf("problems %+v, want %d", ps, len(c.want))
			}
			for _, w := range c.want {
				found := false
				for _, p := range ps {
					found = found || p.Path == w.path && p.Line == w.line && strings.Contains(p.Message, w.text)
				}
				if !found {
					t.Errorf("problems %+v, want one at %q line %d containing %q", ps, w.path, w.line, w.text)
				}
			}
		})
	}
}

func TestSubagentAgent_AbsolutePathRefused(t *testing.T) {
	dir := writeAgents(t, map[string]string{"reviewer.yaml": cited("reviewer")})
	for _, path := range []string{filepath.Join(dir, "reviewer.yaml"), "/reviewer.yaml", `\reviewer.yaml`} {
		_, ps := Check([]byte(citing("    - agent: '"+path+"'\n")), dir)
		if len(ps) != 1 || ps[0].Line != 8 || !strings.Contains(ps[0].Message, "absolute") {
			t.Errorf("%s: problems %+v, want one at line 8 saying absolute paths are refused", path, ps)
		}
	}
}

// A cited file that cannot be used is exactly one problem, on the line that
// cites it, and it hides none of the other problems of the manifest.
func TestSubagentAgent_UnusableFile(t *testing.T) {
	const maxBytes = 256 << 10
	pad := func(size int) string {
		s := cited("big")
		return s + "#" + strings.Repeat("x", size-len(s)-2) + "\n"
	}
	dir := writeAgents(t, map[string]string{
		"folder/keep.txt": "",
		"limit.yaml":      pad(maxBytes),
		"big.yaml":        pad(maxBytes + 1),
		"problem.yaml":    cited("a") + "capabilities:\n  tools:\n    - read\n    - teleport\nlimits:\n  max_duration: 2 minutes\n",
		"unknown.yaml":    cited("a") + "limits:\n  max_tokns: 10\n",
		"syntax.yaml":     cited("a") + "capabilities:\n  tools: [read\n",
		"pipeline.yaml":   "flow: letters\nabout: x\n",
		// The chain is checked to the end, each path relative to the file that cites it.
		"sub/middle.yaml":      strings.Replace(citing("    - agent: ../sub2/missing.yaml\n"), "lead", "middle\n  description: d", 1),
		"sub/middle-bad.yaml":  strings.Replace(citing("    - agent: ../sub2/bad.yaml\n"), "lead", "middle\n  description: d", 1),
		"sub/middle-good.yaml": strings.Replace(citing("    - agent: ../sub2/good.yaml\n"), "lead", "middle\n  description: d", 1),
		"sub2/good.yaml":       cited("good"),
		"sub2/bad.yaml":        cited("bad") + "capabilities:\n  tools: [teleport]\n",
	})
	for _, c := range []struct {
		name string
		path string
		want []string // regexps the message must match; nil = the file is fine
	}{
		{"missing", "nowhere.yaml", []string{`nowhere\.yaml`}},
		{"directory", "folder", []string{`folder`}},
		{"at the size limit", "limit.yaml", nil},
		{"over the size limit", "big.yaml", []string{`big\.yaml`, `large`}},
		{"first problem with its line", "problem.yaml", []string{`problem\.yaml`, `\b9\b`, `tool unknown "teleport"`}},
		{"unknown key", "unknown.yaml", []string{`unknown\.yaml`, `\b7\b`, `max_tokns`}},
		{"syntax error", "./syntax.yaml", []string{`\./syntax\.yaml`, `line \d+`}},
		{"flow", "pipeline.yaml", []string{`pipeline\.yaml`, `(?i)\bflow\b`}},
		{"chain that is fine", "sub/middle-good.yaml", nil},
		{"chain to a missing file", "sub/middle.yaml", []string{`sub/middle\.yaml`, `\b9\b`, `\.\./sub2/missing\.yaml`}},
		{"chain to an invalid file", "sub/middle-bad.yaml", []string{`sub/middle-bad\.yaml`, `\b9\b`, `\.\./sub2/bad\.yaml`, `teleport`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			src := citing("    - agent: "+c.path+"\n") + "limits:\n  max_duration: soon\n"
			_, ps := Check([]byte(src), dir)
			var mine, others []Problem
			for _, p := range ps {
				if p.Path == "limits.max_duration" {
					others = append(others, p)
				} else {
					mine = append(mine, p)
				}
			}
			if len(others) != 1 || others[0].Line != 10 {
				t.Errorf("problems %+v, want limits.max_duration at line 10 still reported", ps)
			}
			if c.want == nil {
				if len(mine) != 0 {
					t.Errorf("problems %+v, want none for the entry", mine)
				}
				return
			}
			if len(mine) != 1 || mine[0].Path != "capabilities.subagents[0].agent" || mine[0].Line != 8 {
				t.Fatalf("problems %+v, want one at capabilities.subagents[0].agent line 8", mine)
			}
			for _, re := range c.want {
				if !regexp.MustCompile(re).MatchString(mine[0].Message) {
					t.Errorf("message %q, want it to match %q", mine[0].Message, re)
				}
			}
			// The decoder's own complaint about the flow key does not say what the file is.
			if c.name == "flow" && strings.Contains(mine[0].Message, "not found in type") {
				t.Errorf("message %q, want it to say the file is a flow", mine[0].Message)
			}

			lead := filepath.Join(dir, "lead.yaml")
			if err := os.WriteFile(lead, []byte(citing("    - agent: "+c.path+"\n")), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(lead); err == nil || !strings.Contains(err.Error(), c.path) {
				t.Errorf("Load = %v, want an error naming %s", err, c.path)
			}
		})
	}
}

// Agents may cite each other: loading ends, and a real problem inside the
// circle is still found whatever the order the files are visited in.
func TestSubagentAgent_Cycles(t *testing.T) {
	agent := func(name string, cites ...string) string {
		s := strings.Replace(citing(""), "lead", name+"\n  description: about "+name, 1)
		for _, c := range cites {
			s += "    - agent: " + c + "\n"
		}
		return s
	}
	for _, c := range []struct {
		name  string
		files map[string]string // a.yaml is the one loaded
		bad   []int             // the entries of a.yaml with a problem
	}{
		{"itself", map[string]string{"a.yaml": agent("a", "a.yaml")}, nil},
		{"each other", map[string]string{"a.yaml": agent("a", "b.yaml"), "b.yaml": agent("b", "./a.yaml")}, nil},
		{"three in a circle", map[string]string{
			"a.yaml": agent("a", "b.yaml"), "b.yaml": agent("b", "c.yaml"), "c.yaml": agent("c", "a.yaml"),
		}, nil},
		{"invalid inside a circle", map[string]string{
			"a.yaml": agent("a", "b.yaml"), "b.yaml": agent("b", "a.yaml") + "limits:\n  max_duration: soon\n",
		}, []int{0}},
		{"valid citing invalid, visited first", map[string]string{
			"a.yaml": agent("a", "b.yaml", "c.yaml"), "b.yaml": agent("b", "c.yaml"), "c.yaml": agent("c", "b.yaml", "missing.yaml"),
		}, []int{0, 1}},
		{"valid citing invalid, visited last", map[string]string{
			"a.yaml": agent("a", "c.yaml", "b.yaml"), "b.yaml": agent("b", "c.yaml"), "c.yaml": agent("c", "b.yaml", "missing.yaml"),
		}, []int{0, 1}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := writeAgents(t, c.files)
			_, ps := Check([]byte(c.files["a.yaml"]), dir)
			if len(ps) != len(c.bad) {
				t.Fatalf("problems %+v, want %d", ps, len(c.bad))
			}
			for _, i := range c.bad {
				path := fmt.Sprintf("capabilities.subagents[%d].agent", i)
				found := false
				for _, p := range ps {
					found = found || p.Path == path && p.Line == 9+i
				}
				if !found {
					t.Errorf("problems %+v, want one at %s line %d", ps, path, 9+i)
				}
			}
			if _, err := Load(filepath.Join(dir, "a.yaml")); (err != nil) != (len(c.bad) > 0) {
				t.Errorf("Load = %v, want an error: %v", err, len(c.bad) > 0)
			}
		})
	}
}

// The file being checked is part of the circle: its text wins over the disk,
// and its own problem is told once.
func TestSubagentAgent_CircleThroughTheCheckedFile(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	body := func(name, cites, duration string) string {
		return "identity: { name: " + name + ", description: d, provider: ollama, model: m }\n" +
			"capabilities:\n  tools: [delegate]\n  subagents:\n    - agent: " + cites + "\n" +
			"limits:\n  max_duration: " + duration + "\n"
	}
	a := write("a.yaml", body("a", "./b.yaml", "soon"))
	write("b.yaml", body("b", "./a.yaml", "1m"))

	_, ps := CheckFile([]byte(body("a", "./b.yaml", "soon")), a)
	if len(ps) != 1 || ps[0].Path != "limits.max_duration" {
		t.Errorf("problems = %+v, want only limits.max_duration", ps)
	}
	if _, err := Load(a); err == nil || strings.Contains(err.Error(), "subagent file") {
		t.Errorf("Load = %v, want the problem of the file itself", err)
	}
	if _, ps := CheckFile([]byte(body("a", "./b.yaml", "1m")), a); len(ps) != 0 {
		t.Errorf("fixed but not saved: problems = %+v, want none", ps)
	}
}

// Spec.Path tells which file a Spec is, whatever Spec.File is made to say.
func TestSpec_Path(t *testing.T) {
	dir := writeAgents(t, map[string]string{"agents/a.yaml": cited("a")})
	t.Chdir(dir)
	rel := filepath.Join("agents", "a.yaml")
	abs, err := filepath.Abs(rel)
	if err != nil {
		t.Fatal(err)
	}

	for _, given := range []string{rel, abs} {
		loaded, err := Load(given)
		if err != nil {
			t.Fatal(err)
		}
		checked, ps := CheckFile([]byte(cited("a")), given)
		if len(ps) != 0 {
			t.Fatalf("problems %+v, want none", ps)
		}
		if loaded.Path != abs || checked.Path != abs {
			t.Errorf("Path of %s = %q after Load, %q after CheckFile, want %q", given, loaded.Path, checked.Path, abs)
		}
	}
	if spec, _ := Check([]byte(cited("a")), dir); spec.Path != "" {
		t.Errorf("Path after Check = %q, want none: the file is unknown", spec.Path)
	}

	// It is not a key.
	if _, ps := Check([]byte(cited("a")+"path: x.yaml\n"), dir); len(ps) != 1 || ps[0].Line != 6 || !strings.Contains(ps[0].Message, "path") {
		t.Errorf("a manifest with path: = %+v, want one problem at line 6", ps)
	}
}
