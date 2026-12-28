package miniprogram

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

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

const (
	testMiniProgram  = "wx0123456789abcdef"
	otherMiniProgram = "wxfedcba9876543210"
)

func testHost(t *testing.T) *Host {
	t.Helper()
	jar, err := OpenJar(filepath.Join(t.TempDir(), "jar.json"))
	if err != nil {
		t.Fatal(err)
	}
	h, err := New(Options{
		Program: wechat.MiniProgram{AppID: testMiniProgram, Name: "Test", Version: 7},
		Page:    "/pages/a?x=1",
		Jar:     jar,
		Library: map[string][]byte{"WAWebview.js": []byte("library")},
		App: map[string][]byte{
			"app-config.json": []byte(`{"entryPagePath":"pages/a.html","pages":["pages/a"],"page":{"pages/a.html":{}}}`),
			"app-service.js":  []byte("logic"),
			"page-frame.html": []byte(`<html><head><meta http-equiv="Content-Security-Policy" content="x"></head><body>templates</body></html>`),
			"pages/a.html":    []byte("<script>start</script>"),
		},
		Login: func(context.Context) (string, error) { return "code", nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	h.listenAt(1234)
	return h
}

func (h *Host) call(method, address string, header map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, address, nil)
	for key, value := range header {
		r.Header.Set(key, value)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestAPINeedsTheShell(t *testing.T) {
	h := testHost(t)
	good := map[string]string{"X-Token": h.token, "Origin": h.origin}
	if w := h.call("POST", h.origin+"/api/login", good); w.Code != 200 || !strings.Contains(w.Body.String(), `"code"`) {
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
		if w := h.call(try.method, try.address, try.header); w.Code != try.want {
			t.Errorf("%s: got %d, want %d", name, w.Code, try.want)
		}
	}
	h.Phones = func(context.Context) ([]wechat.MiniProgramPhone, error) {
		return []wechat.MiniProgramPhone{{Shown: "138****0000", IV: "iv"}}, nil
	}
	if w := h.call("POST", h.origin+"/api/phones", good); w.Code != 200 || !strings.Contains(w.Body.String(), `"show_mobile":"138****0000"`) {
		t.Errorf("no phone numbers: %d %s", w.Code, w.Body)
	}
	if w := h.call("POST", h.origin+"/api/phones", map[string]string{"X-Token": h.token, "Origin": h.appOrigin}); w.Code != 403 {
		t.Error("the program could list phone numbers itself")
	}
	h.Login, h.Phones = nil, nil
	for _, name := range []string{"login", "phones"} {
		if w := h.call("POST", h.origin+"/api/"+name, good); w.Code == 200 {
			t.Errorf("%s worked while sign-in was off", name)
		}
	}
}

func TestPage(t *testing.T) {
	h := testHost(t)
	base := h.appOrigin + "/" + h.asset + "/"
	w := h.call("GET", base+"view.html?page=pages/a&id=1", nil)
	body, last := w.Body.String(), -1
	for _, part := range []string{"config.js", "bridge.js", "view.js", "lib/WAWebview.js", "templates", "<script>start</script>"} {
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
		if w := h.call("GET", base+name, nil); w.Code == 200 {
			t.Errorf("served %s", name)
		}
	}
	launch := h.config["appLaunchInfo"].(map[string]any)
	if launch["path"] != "pages/a" || launch["query"].(map[string]string)["x"] != "1" {
		t.Errorf("launch = %v", launch)
	}
}

func TestJar(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "jar.json")
	jar, err := OpenJar(path)
	if err != nil {
		t.Fatal(err)
	}
	// Two programs saving at once must keep each other's values.
	var group sync.WaitGroup
	for _, app := range []string{testMiniProgram, otherMiniProgram} {
		for _, key := range []string{"a", "b", "c", "d", "e"} {
			group.Go(func() {
				if err := jar.set(app, key, json.RawMessage(`{"data":"`+app+`"}`)); err != nil {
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
	if err != nil {
		t.Fatal(err)
	}
	if os.PathSeparator == '/' && info.Mode().Perm() != 0600 {
		t.Fatalf("mode %v", info.Mode())
	}
	if err = jar.set(testMiniProgram, "big", json.RawMessage(`"`+strings.Repeat("x", maxStorage)+`"`)); err == nil {
		t.Error("stored more than the limit")
	}
	for _, text := range []string{`{"name":"x"}`, `{"package":{"a":1}}`, `[]`, `null`, `no`} {
		other := filepath.Join(t.TempDir(), "other.json")
		if err = os.WriteFile(other, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = OpenJar(other); err == nil {
			t.Errorf("accepted %s as a jar", text)
		}
	}
}

func TestStartSendsOnlyItsOwnSection(t *testing.T) {
	h := testHost(t)
	for _, app := range []string{testMiniProgram, otherMiniProgram} {
		if err := h.Jar.set(app, "key", json.RawMessage(`"`+app+`"`)); err != nil {
			t.Fatal(err)
		}
	}
	w := h.call("POST", h.origin+"/api/start", map[string]string{"X-Token": h.token, "Origin": h.origin})
	if body := w.Body.String(); w.Code != 200 || !strings.Contains(body, `"key":"`+testMiniProgram+`"`) || strings.Contains(body, otherMiniProgram) {
		t.Fatalf("%d %s", w.Code, body)
	}
}

func TestAllowedMiniProgramURL(t *testing.T) {
	domains := []string{"https://api.example.com", "plain.example.com", "https://port.example.com:8443", "https://", "http://insecure.example.com"}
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
		if got := allowedURL(target, domains); got != want {
			t.Errorf("%s: got %v", address, got)
		}
	}
}

func TestRequest(t *testing.T) {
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
	h := testHost(t)
	h.Program.RequestDomains = []string{server.URL}
	call := apiCall{URL: server.URL + "/", Method: "post", Text: "text", Header: map[string]any{"referer": "https://forged.example", "x-app": 5}}

	// The real client refuses this machine, even for a listed name.
	h.client = newClient(h.Program.RequestDomains)
	if _, err := h.request(t.Context(), call); err == nil || !strings.Contains(err.Error(), "private address refused") {
		t.Fatalf("reached a private address: %v", err)
	}
	h.client.Transport = server.Client().Transport
	reply, err := h.request(t.Context(), call)
	if err != nil {
		t.Fatal(err)
	}
	if want := "POST text https://servicewechat.com/" + testMiniProgram + "/7/page-frame.html 5"; reply.StatusCode != http.StatusTeapot || reply.Header["X-Seen"] != want || string(reply.Body) != "\x00\xff" {
		t.Fatalf("reply = %+v", reply)
	}
	// Files have a server list of their own.
	call.Upload = true
	if _, err = h.request(t.Context(), call); err == nil || !strings.Contains(err.Error(), "domain list") {
		t.Fatalf("uploaded to a server that takes only requests: %v", err)
	}
	h.Program.UploadDomains = []string{server.URL}
	if _, err = h.request(t.Context(), call); err != nil {
		t.Fatalf("could not upload: %v", err)
	}
	call.Upload = false
	call.URL = server.URL + "/away"
	if _, err = h.request(t.Context(), call); err == nil || !strings.Contains(err.Error(), "outside the program's list") {
		t.Fatalf("followed a redirect: %v", err)
	}
	call.URL = "https://elsewhere.example/"
	if _, err = h.request(t.Context(), call); err == nil {
		t.Fatal("called an unlisted server")
	}
}
