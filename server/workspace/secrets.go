package workspace

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"github.com/Federicoand98/mani/config"
	"github.com/Federicoand98/mani/manifest"
	"github.com/Federicoand98/mani/tool/mcp"
)

// secretName is the name a manifest can write as ${NAME}.
var secretName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// handleListSecrets lists the names of the Secrets, never their values.
func (s *Server) handleListSecrets(w http.ResponseWriter, r *http.Request) {
	auth, err := config.LoadAuth()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	out := SecretList{Secrets: []Secret{}}
	for name := range auth.Secrets {
		_, env := os.LookupEnv(name) // the environment wins even when empty
		out.Secrets = append(out.Secrets, Secret{Name: name, Env: env})
	}
	sort.Slice(out.Secrets, func(i, j int) bool { return out.Secrets[i].Name < out.Secrets[j].Name })
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handlePutSecret(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !secretName.MatchString(name) {
		writeError(w, http.StatusBadRequest, "a Secret name is letters, digits and _, not starting with a digit")
		return
	}
	var in SecretInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
		return
	}
	if in.Value == "" {
		writeError(w, http.StatusBadRequest, "a Secret needs a value")
		return
	}
	if err := config.UpdateAuth(func(a *config.Auth) { a.SetSecret(name, in.Value) }); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleDeleteSecret(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	found := false
	err := config.UpdateAuth(func(a *config.Auth) {
		_, found = a.Secret(name)
		a.DeleteSecret(name)
	})
	switch {
	case err != nil:
		writeError(w, http.StatusInternalServerError, err.Error())
	case !found:
		writeError(w, http.StatusNotFound, "no Secret named "+name)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// handleTestMCP connects to one server of a manifest text, lists its tools
// and disconnects. Problems elsewhere in the manifest do not stop it.
func (s *Server) handleTestMCP(w http.ResponseWriter, r *http.Request) {
	var in MCPTestInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "bad request body: "+err.Error())
		return
	}
	server, msg, code := s.mcpServer(in.Text, in.Path, in.Server)
	if server == nil {
		if code == http.StatusOK {
			writeJSON(w, http.StatusOK, MCPTestResult{Tools: []MCPTool{}, Error: msg})
		} else {
			writeError(w, code, msg)
		}
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), testTimeout)
	defer cancel()
	sess, err := mcp.Connect(ctx, mcp.ServerSpec{
		Name: server.Name, Command: server.Command, Args: server.Args,
		URL: server.URL, Headers: server.Headers,
	})
	if err != nil {
		writeJSON(w, http.StatusOK, MCPTestResult{Tools: []MCPTool{}, Error: err.Error(), NeedsSignIn: errors.Is(err, mcp.ErrNeedsSignIn)})
		return
	}
	defer sess.Close()
	out := MCPTestResult{OK: true, Transport: sess.Transport(), Tools: []MCPTool{}}
	for _, t := range sess.Tools() {
		out.Tools = append(out.Tools, MCPTool{Name: t.Name(), Description: t.Description()})
	}
	writeJSON(w, http.StatusOK, out)
}

// mcpServer finds the named server in a manifest text that may not be saved
// yet; path places it, so !include resolves next to the file. With no server,
// code says why: 200 means a parse error (a ${VAR} with no value, bad YAML)
// that left no servers, and msg is that problem.
func (s *Server) mcpServer(text, path, name string) (srv *manifest.MCPSpec, msg string, code int) {
	dir := s.opt.Dir
	if path != "" {
		abs, err := s.resolve(path, true)
		if err != nil {
			return nil, err.Error(), http.StatusBadRequest
		}
		dir = filepath.Dir(abs)
	}
	spec, ps := manifest.Check([]byte(text), dir)
	for i := range spec.Capabilities.MCP {
		if spec.Capabilities.MCP[i].Name == name {
			return &spec.Capabilities.MCP[i], "", http.StatusOK
		}
	}
	if len(ps) > 0 && len(spec.Capabilities.MCP) == 0 {
		return nil, ps[0].Message, http.StatusOK
	}
	return nil, "no mcp server named " + name + " in this manifest", http.StatusNotFound
}
