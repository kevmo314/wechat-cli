package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/kevmo314/wechat-cli/internal/native"
)

const (
	testMiniProgram  = "wx0123456789abcdef"
	otherMiniProgram = "wxfedcba9876543210"
)

func testMiniProgramHost(t *testing.T) *miniProgramHost {
	t.Helper()
	jar, err := openMiniProgramJar(filepath.Join(t.TempDir(), "jar.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := &miniProgramHost{
		program: native.MiniProgram{AppID: testMiniProgram, Name: "Test", Version: 7},
		jar:     jar,
		library: map[string][]byte{"WAWebview.js": []byte("library")},
		app: map[string][]byte{
			"app-config.json": []byte(`{"entryPagePath":"pages/a.html","pages":["pages/a"],"page":{"pages/a.html":{}}}`),
			"app-service.js":  []byte("logic"),
			"page-frame.html": []byte(`<html><head><meta http-equiv="Content-Security-Policy" content="x"></head><body>templates</body></html>`),
			"pages/a.html":    []byte("<script>start</script>"),
		},
		login: func(context.Context) (string, error) { return "code", nil },
	}
	if err = h.configure("/pages/a?x=1"); err != nil {
		t.Fatal(err)
	}
	h.listenAt(1234)
	return h
}

func (h *miniProgramHost) call(method, address string, header map[string]string, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, address, strings.NewReader(body))
	for key, value := range header {
		r.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestMiniProgramAPINeedsTheShell(t *testing.T) {
	h := testMiniProgramHost(t)
	good := map[string]string{"X-Token": h.token, "Origin": h.origin}
	if w := h.call("POST", h.origin+"/api/login", good, ""); w.Code != 200 || !strings.Contains(w.Body.String(), `"code"`) {
		t.Fatalf("shell was refused: %d %s", w.Code, w.Body)
	}
	for name, try := range map[string]struct {
		method, address string
		header          map[string]string
		want            int
	}{
		"no token":       {"POST", h.origin + "/api/login", map[string]string{"Origin": h.origin}, 403},
		"wrong token":    {"POST", h.origin + "/api/login", map[string]string{"X-Token": "x", "Origin": h.origin}, 403},
		"program origin": {"POST", h.origin + "/api/login", map[string]string{"X-Token": h.token, "Origin": h.appOrigin}, 403},
		"no origin":      {"POST", h.origin + "/api/login", map[string]string{"X-Token": h.token}, 403},
		"program host":   {"POST", h.appOrigin + "/api/login", good, 404},
		"rebound host":   {"POST", "http://evil.example:1234/api/login", good, 403},
		"get":            {"GET", h.origin + "/api/login", good, 403},
		"asset on shell": {"GET", h.origin + "/" + h.asset + "/app/app-service.js", nil, 404},
		"no asset key":   {"GET", h.appOrigin + "/app/app-service.js", nil, 404},
	} {
		if w := h.call(try.method, try.address, try.header, ""); w.Code != try.want {
			t.Errorf("%s: got %d, want %d", name, w.Code, try.want)
		}
	}
	h.login = nil
	if w := h.call("POST", h.origin+"/api/login", good, ""); w.Code == 200 {
		t.Error("signed in while sign-in was off")
	}
}

func TestMiniProgramPage(t *testing.T) {
	h := testMiniProgramHost(t)
	base := h.appOrigin + "/" + h.asset + "/"
	w := h.call("GET", base+"view.html?page=pages/a&id=1", nil, "")
	body, last := w.Body.String(), -1
	for _, part := range []string{"config.js", "bridge.js", "view.js", "lib/WAWebview.js", "templates", "<script>start</script>", "</body>"} {
		i := strings.Index(body, part)
		if i <= last {
			t.Fatalf("%q is missing or out of order in %s", part, body)
		}
		last = i
	}
	if strings.Contains(body, `http-equiv="Content-Security-Policy"`) {
		t.Error("the package's own policy is still active")
	}
	policy := w.Header().Get("Content-Security-Policy")
	for _, part := range []string{"default-src 'none'", "connect-src " + base + ";", "form-action 'none'", "sandbox "} {
		if !strings.Contains(policy, part) {
			t.Errorf("policy lacks %q: %s", part, policy)
		}
	}
	for _, name := range []string{"view.html?page=pages/missing", "app/missing", "lib/../app/app-service.js", "shell.js"} {
		if w := h.call("GET", base+name, nil, ""); w.Code == 200 {
			t.Errorf("served %s", name)
		}
	}
	launch := h.config["appLaunchInfo"].(map[string]any)
	if launch["path"] != "pages/a" || launch["query"].(map[string]string)["x"] != "1" {
		t.Errorf("launch = %v", launch)
	}
}

func TestMiniProgramJar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "jar.json")
	jar, err := openMiniProgramJar(path)
	if err != nil {
		t.Fatal(err)
	}
	// Two programs saving at once must keep each other's values.
	var group sync.WaitGroup
	for _, app := range []string{testMiniProgram, otherMiniProgram} {
		for _, key := range []string{"a", "b", "c", "d", "e"} {
			group.Go(func() {
				if err := (miniProgramJar{path}).set(app, key, json.RawMessage(`{"data":"`+app+`"}`)); err != nil {
					t.Error(err)
				}
			})
		}
	}
	group.Wait()
	if err = jar.set(testMiniProgram, "a", json.RawMessage("null")); err != nil {
		t.Fatal(err)
	}
	saved, err := jar.read()
	if err != nil || len(saved[testMiniProgram]) != 4 || len(saved[otherMiniProgram]) != 5 {
		t.Fatalf("saved %v, %v", saved, err)
	}
	info, err := os.Stat(path)
	if err != nil || (os.PathSeparator == '/' && info.Mode().Perm() != 0600) {
		t.Fatalf("mode %v, %v", info.Mode(), err)
	}
	if err = jar.set(testMiniProgram, "big", json.RawMessage(`"`+strings.Repeat("x", maxMiniProgramStorage)+`"`)); err == nil {
		t.Error("stored more than the limit")
	}
	for _, text := range []string{`{"name":"x"}`, `{"package":{"a":1}}`, `[]`, `no`} {
		other := filepath.Join(t.TempDir(), "other.json")
		if err = os.WriteFile(other, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = openMiniProgramJar(other); err == nil {
			t.Errorf("accepted %s as a jar", text)
		}
	}
}

func TestMiniProgramStartSendsOnlyItsOwnSection(t *testing.T) {
	h := testMiniProgramHost(t)
	for _, app := range []string{testMiniProgram, otherMiniProgram} {
		if err := h.jar.set(app, "key", json.RawMessage(`"`+app+`"`)); err != nil {
			t.Fatal(err)
		}
	}
	w := h.call("POST", h.origin+"/api/start", map[string]string{"X-Token": h.token, "Origin": h.origin}, "")
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, `"key":"`+testMiniProgram+`"`) || strings.Contains(body, otherMiniProgram) {
		t.Fatalf("%d %s", w.Code, body)
	}
}

func TestAllowedMiniProgramURL(t *testing.T) {
	domains := []string{"https://api.example.com", "plain.example.com", "https://port.example.com:8443", "http://", "http://insecure.example.com"}
	for address, want := range map[string]bool{
		"https://api.example.com/x":          true,
		"https://API.example.com:443/x":      true,
		"https://plain.example.com/x":        true,
		"https://port.example.com:8443/x":    true,
		"https://port.example.com/x":         false,
		"http://api.example.com/x":           false,
		"https://api.example.com.evil.com/x": false,
		"https://evil.com/api.example.com":   false,
		"https://user@api.example.com/x":     false,
		"https://insecure.example.com/x":     false,
		"https:///x":                         false,
	} {
		target, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := allowedMiniProgramURL(target, domains); got != want {
			t.Errorf("%s: got %v", address, got)
		}
	}
}

func TestMiniProgramRequest(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/away" {
			http.Redirect(w, r, "https://elsewhere.example/", http.StatusFound)
			return
		}
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("X-Seen", r.Method+" "+string(body)+" "+r.Header.Get("Referer")+" "+r.Header.Get("X-App"))
		w.WriteHeader(http.StatusTeapot)
		_, _ = w.Write([]byte{0, 255})
	}))
	defer server.Close()
	h := testMiniProgramHost(t)
	h.program.RequestDomains = []string{server.URL}
	call := miniProgramCall{URL: server.URL + "/", Method: "post", Data: "text", Header: map[string]any{"referer": "https://forged.example", "x-app": 5}}

	// The real client refuses this machine, even for a listed name.
	h.client = miniProgramClient(h.program.RequestDomains)
	if _, err := h.request(t.Context(), call); err == nil || !strings.Contains(err.Error(), "private address refused") {
		t.Fatalf("reached a private address: %v", err)
	}
	redirects := h.client.CheckRedirect
	h.client = server.Client()
	h.client.CheckRedirect = redirects
	reply, err := h.request(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	if want := "POST text https://servicewechat.com/" + testMiniProgram + "/7/page-frame.html 5"; reply.StatusCode != http.StatusTeapot || reply.Header["X-Seen"] != want || string(reply.Body) != "\x00\xff" {
		t.Fatalf("reply = %+v", reply)
	}
	call.URL = server.URL + "/away"
	if _, err = h.request(t.Context(), call); err == nil || !strings.Contains(err.Error(), "outside the program's list") {
		t.Fatalf("followed a redirect: %v", err)
	}
	call.URL = "https://elsewhere.example/"
	if _, err = h.request(t.Context(), call); err == nil {
		t.Fatal("called an unlisted server")
	}
}

func TestParseMiniProgramLocation(t *testing.T) {
	if place, err := parseMiniProgramLocation("31.2, 121.4"); err != nil || place["latitude"] != 31.2 || place["longitude"] != 121.4 {
		t.Fatalf("%v, %v", place, err)
	}
	for _, value := range []string{"31.2", "x,1", "91,0", "0,181", "NaN,0"} {
		if _, err := parseMiniProgramLocation(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}
