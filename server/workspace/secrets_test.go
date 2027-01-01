package workspace

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Federicoand98/mani/config"
)

const secretValue = "s3cr3t-never-leaves-4242"

// send is f.do that also returns the raw body, to check what leaves the server.
func (f *fixture) send(method, path, body string) (int, string) {
	f.t.Helper()
	r := httptest.NewRequest(method, "http://"+host+path, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(f.cookie)
	w := f.raw(r)
	return w.Code, w.Body.String()
}

func TestSecrets_SetListDeleteNeverReturnTheValue(t *testing.T) {
	f := newFixture(t)
	t.Setenv("ZETA_TOKEN", "") // registers the restore
	os.Unsetenv("ZETA_TOKEN")
	t.Setenv("ALPHA_TOKEN", "") // registers the restore
	os.Unsetenv("ALPHA_TOKEN")

	var bodies []string
	for _, name := range []string{"ZETA_TOKEN", "ALPHA_TOKEN"} {
		code, body := f.send("PUT", "/api/secrets/"+name, `{"value":"`+secretValue+`"}`)
		if code != 204 {
			t.Fatalf("PUT %s: %d %s", name, code, body)
		}
		bodies = append(bodies, body)
	}

	code, body := f.send("GET", "/api/secrets", "")
	bodies = append(bodies, body)
	var list SecretList
	if code := f.do("GET", "/api/secrets", "", &list); code != 200 {
		t.Fatalf("GET: %d", code)
	}
	if code != 200 || len(list.Secrets) != 2 ||
		list.Secrets[0] != (Secret{Name: "ALPHA_TOKEN"}) || list.Secrets[1] != (Secret{Name: "ZETA_TOKEN"}) {
		t.Errorf("list = %d %+v, want ALPHA_TOKEN, ZETA_TOKEN sorted, env false", code, list.Secrets)
	}

	if v, ok := config.LookupSecret("ALPHA_TOKEN"); !ok || v != secretValue {
		t.Errorf("auth.json has %q, %v", v, ok)
	}

	code, body = f.send("DELETE", "/api/secrets/ALPHA_TOKEN", "")
	bodies = append(bodies, body)
	if code != 204 {
		t.Errorf("DELETE: %d %s", code, body)
	}
	if code, _ := f.send("DELETE", "/api/secrets/ALPHA_TOKEN", ""); code != 404 {
		t.Errorf("DELETE twice: %d, want 404", code)
	}
	f.do("GET", "/api/secrets", "", &list)
	if len(list.Secrets) != 1 || list.Secrets[0].Name != "ZETA_TOKEN" {
		t.Errorf("after DELETE: %+v", list.Secrets)
	}

	for _, b := range bodies {
		if strings.Contains(b, secretValue) {
			t.Errorf("a response carries the value: %s", b)
		}
	}
}

func TestSecrets_CoveredByEnvironment(t *testing.T) {
	f := newFixture(t)
	t.Setenv("COVERED_TOKEN", "from-env")
	if code, body := f.send("PUT", "/api/secrets/COVERED_TOKEN", `{"value":"`+secretValue+`"}`); code != 204 {
		t.Fatalf("PUT: %d %s", code, body)
	}
	var list SecretList
	f.do("GET", "/api/secrets", "", &list)
	if len(list.Secrets) != 1 || list.Secrets[0] != (Secret{Name: "COVERED_TOKEN", Env: true}) {
		t.Errorf("list = %+v, want COVERED_TOKEN env true", list.Secrets)
	}
}

func TestSecrets_RefusesBadInput(t *testing.T) {
	f := newFixture(t)
	for _, tc := range []struct{ name, body string }{
		{"1BAD", `{"value":"x"}`},
		{"a-b", `{"value":"x"}`},
		{"GOOD_NAME", `{"value":""}`},
		{"GOOD_NAME", `{}`},
	} {
		var e APIError
		if code := f.do("PUT", "/api/secrets/"+tc.name, tc.body, &e); code != 400 || e.Error == "" {
			t.Errorf("PUT %s %s: %d %+v, want 400", tc.name, tc.body, code, e)
		}
	}
	if _, ok := config.LookupSecret("GOOD_NAME"); ok {
		t.Error("an empty value was saved")
	}
}

func TestSecrets_CorruptAuthFile(t *testing.T) {
	f := newFixture(t)
	if err := os.MkdirAll(filepath.Dir(config.AuthPath()), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.AuthPath(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	var e APIError
	if code := f.do("GET", "/api/secrets", "", &e); code != 500 || e.Error == "" {
		t.Errorf("GET on a corrupt auth.json: %d %+v, want 500", code, e)
	}
}

func TestSecrets_AuthFileStaysPrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no unix permissions")
	}
	f := newFixture(t)
	if code, body := f.send("PUT", "/api/secrets/PRIVATE_TOKEN", `{"value":"x"}`); code != 204 {
		t.Fatalf("PUT: %d %s", code, body)
	}
	st, err := os.Stat(config.AuthPath())
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Errorf("auth.json mode = %o, want 600", st.Mode().Perm())
	}
}
