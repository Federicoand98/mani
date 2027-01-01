package manifest

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
)

// agentFile is a manifest cited by subagents[].agent, read once however many
// times it is cited.
type agentFile struct {
	identity   IdentitySpec
	unreadable bool   // no usable Spec: identity is unknown
	problem    string // the first problem of the file itself, "" when it has none
	cites      []citation
}

type citation struct {
	path string // as the citing manifest writes it
	line int
	file *agentFile
}

// agentLoader reads the cited manifests, keyed by fileKey. Two agents
// may cite each other: a file already being read is not read again, so a
// circle ends. Refusing to call an agent twice in a chain is up to the run.
type agentLoader map[string]*agentFile

// resolveAgents reads the manifests cited by subagents[].agent, relative to
// baseDir, and takes from them the name and description the entry leaves out.
// What is wrong with a cited file is kept for Problems, which has the line.
// path is the file s comes from, or "" when unknown: a file that cites it back
// then gets s, not what is on disk, and the problems of s are not told twice.
func (s *Spec) resolveAgents(baseDir, path string) {
	loader := agentLoader{}
	if path != "" {
		loader[fileKey(path)] = &agentFile{identity: s.Identity}
	}
	cites := loader.resolve(s, baseDir)
	// Only now is every file read: before, a file inside a circle would look
	// fine because the one that makes it invalid was still being read.
	for i, c := range cites {
		if c.file != nil {
			s.Capabilities.Subagents[i].agentErr = c.file.firstProblem(map[*agentFile]bool{})
		}
	}
}

// resolve fills in the subagents of s and returns one citation per entry, with
// a nil file for an entry written inline.
func (l agentLoader) resolve(s *Spec, baseDir string) []citation {
	subagents := s.Capabilities.Subagents
	cites := make([]citation, len(subagents))
	for i := range subagents {
		sa := &subagents[i]
		if sa.Agent == "" {
			continue
		}
		sa.File = filepath.Join(baseDir, filepath.FromSlash(sa.Agent))
		f := l.load(baseDir, sa.Agent)
		cites[i] = citation{path: sa.Agent, file: f}
		if f.unreadable {
			sa.agentErr = f.problem
			continue
		}
		if sa.Name == "" {
			sa.Name = f.identity.Name
		}
		if sa.Description == "" {
			sa.Description = f.identity.Description
		}
	}
	return cites
}

func (l agentLoader) load(baseDir, rel string) *agentFile {
	if isAbsolute(rel) { // before the key: joined to baseDir it may name a real file
		return &agentFile{unreadable: true, problem: errAbsolutePath.Error()}
	}
	full := filepath.Join(baseDir, filepath.FromSlash(rel))
	key := fileKey(full)
	if f, ok := l[key]; ok {
		return f
	}
	f := &agentFile{}
	l[key] = f

	unreadable := func(problem string) *agentFile {
		f.unreadable, f.problem = true, problem
		return f
	}
	text, err := readRelative(baseDir, rel)
	if errors.Is(err, fs.ErrNotExist) {
		return unreadable("file not found") // the system's wording differs, and shows the full path
	}
	if err != nil {
		return unreadable(err.Error())
	}
	data := []byte(text)
	if flow, err := isFlow(data); err == nil && flow {
		return unreadable("it is a flow, not an agent manifest")
	}
	dir := filepath.Dir(full)
	spec, written, err := parse(data, dir, "")
	if err != nil {
		return unreadable(parseProblems(err)[0].Message) // it names the line already
	}

	f.identity = spec.Identity // before the files it cites: they may cite it back
	for i, c := range l.resolve(&spec, dir) {
		if c.file != nil {
			c.line = lineAt(written, fmt.Sprintf("capabilities.subagents[%d].agent", i))
			f.cites = append(f.cites, c)
		}
	}
	if ps := spec.Problems(); len(ps) > 0 {
		f.problem = withLine(lineAt(written, ps[0].Path), ps[0].Message)
	}
	return f
}

// firstProblem looks in the file, then in the ones it cites; "" when all are valid.
func (f *agentFile) firstProblem(seen map[*agentFile]bool) string {
	if seen[f] {
		return ""
	}
	seen[f] = true
	if f.problem != "" {
		return f.problem
	}
	for _, c := range f.cites {
		if p := c.file.firstProblem(seen); p != "" {
			return withLine(c.line, fmt.Sprintf("subagent file %q: %s", c.path, p))
		}
	}
	return ""
}

func withLine(line int, msg string) string {
	if line == 0 {
		return msg
	}
	return fmt.Sprintf("line %d: %s", line, msg)
}

// fileKey names a file the same way whichever folder path leads to it. A link
// to the file itself stays a file of its own: the paths it cites start from the
// folder of the link.
func fileKey(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	dir, name := filepath.Split(path)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	return filepath.Join(dir, name)
}

func isAbsolute(path string) bool {
	return filepath.IsAbs(path) || strings.HasPrefix(path, "/") || strings.HasPrefix(path, `\`)
}
