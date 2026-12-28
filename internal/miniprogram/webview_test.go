package miniprogram

import (
	"context"
	"crypto/tls"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestAllowedWebView(t *testing.T) {
	domains := []string{"https://web.example.test", "plain.test"}
	for address, want := range map[string]bool{
		"https://web.example.test/a?b=1":       true,
		"https://WEB.example.test:443/":        true,
		"https://sub.web.example.test/":        true,
		"https://plain.test/":                  true,
		"https://example.test/":                false,
		"https://notplain.test/":               false,
		"https://plain.test.evil.test/":        false,
		"https://plain.test:8443/":             false,
		"https://user@plain.test/":             false,
		"http://plain.test/":                   false,
		"javascript:alert(1)//plain.test":      false,
		"https://evil.test/https://plain.test": false,
	} {
		target, err := url.Parse(address)
		if err != nil {
			t.Fatal(err)
		}
		if got := allowedWebView(target, domains); got != want {
			t.Errorf("%s: got %v", address, got)
		}
	}
	if target, _ := url.Parse("https://a.test/"); allowedWebView(target, []string{"", "https://", "http://"}) {
		t.Error("an empty entry allowed every site")
	}
}

func TestWebView(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/start":
			w.Header().Set("X-Frame-Options", "DENY")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			http.SetCookie(w, &http.Cookie{Name: "seen", Value: "1", Domain: "example.test"})
			http.SetCookie(w, &http.Cookie{Name: "hidden", Value: "2", HttpOnly: true, Secure: true})
			_, _ = io.WriteString(w, `<!doctype html><html><HEAD lang="x"><script>first()</script></head></html>`)
		case "/api":
			body, _ := io.ReadAll(r.Body)
			hidden, _ := r.Cookie("hidden")
			if hidden == nil {
				hidden = &http.Cookie{}
			}
			_, _ = io.WriteString(w, strings.Join([]string{r.Host, r.Method, r.URL.RawQuery, string(body), r.Header.Get("Origin"), r.Header.Get("Referer"), hidden.Value, r.Header.Get("Sec-Fetch-Site")}, "|"))
			if !strings.Contains(r.UserAgent(), "MicroMessenger") || !strings.HasSuffix(r.UserAgent(), "miniProgram/"+testMiniProgram) {
				t.Errorf("user agent %q", r.UserAgent())
			}
		case "/shared":
			w.Header().Set("Access-Control-Allow-Origin", "https://one.example.test")
			_, _ = io.WriteString(w, r.Header.Get("Origin")+"|"+r.Header.Get("Referer"))
		case "/inside":
			http.Redirect(w, r, "https://two.example.test/next?a=1", http.StatusFound)
		case "/outside":
			http.Redirect(w, r, "https://evil.test/", http.StatusFound)
		}
	}))
	defer server.Close()
	h := testHost(t)
	h.Program.WebDomains = []string{"https://example.test"}
	h.client = &http.Client{Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
		},
	}}

	if w := h.call("GET", "http://webguess.localhost:1234/start", nil); w.Code != http.StatusForbidden {
		t.Fatalf("unknown host: %d", w.Code)
	}
	if _, err := h.webViewURL("https://evil.test/"); err == nil {
		t.Fatal("opened a site outside the list")
	}
	address, err := h.webViewURL("https://one.example.test/start?q=1#part")
	if err != nil {
		t.Fatal(err)
	}
	base, rest, _ := strings.Cut(address, "/start")
	if !strings.HasPrefix(base, "http://web") || !strings.HasSuffix(base, ".localhost:1234") || rest != "?q=1#part" {
		t.Fatalf("address %s", address)
	}
	if again, _ := h.webViewURL("https://ONE.example.test/"); again != base+"/" {
		t.Errorf("a server's origin changed: %s", again)
	}

	w := h.call("GET", base+"/start", nil)
	if script, first := strings.Index(w.Body.String(), webViewScript), strings.Index(w.Body.String(), "first()"); script < strings.Index(w.Body.String(), "<HEAD") || script > first {
		t.Errorf("bridge is missing or late: %s", w.Body)
	}
	if policy := w.Header().Get("Content-Security-Policy"); w.Header().Get("X-Frame-Options") != "" || policy != "frame-ancestors "+h.origin+" http://*.localhost:1234" {
		t.Errorf("framing headers: %v", w.Header())
	}
	if cookies := w.Result().Cookies(); len(cookies) != 1 || cookies[0].Name != "seen" || cookies[0].Domain != "" || cookies[0].SameSite != http.SameSiteNoneMode {
		t.Errorf("browser cookies: %v", cookies)
	}

	r := httptest.NewRequest("POST", base+"/api?x=%2F", strings.NewReader("data"))
	r.Header.Set("Origin", base)
	r.Header.Set("Referer", base+"/start?q=1")
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	reply := httptest.NewRecorder()
	h.ServeHTTP(reply, r)
	if want := "one.example.test|POST|x=%2F|data|https://one.example.test|https://one.example.test/start?q=1|2|"; reply.Body.String() != want {
		t.Errorf("server saw %s, want %s", reply.Body, want)
	}

	// Another site of the program sees the real origin and decides who may read.
	other, _ := h.webViewURL("https://two.example.test/")
	for origin, allowed := range map[string]string{base: base, strings.TrimSuffix(other, "/"): "https://one.example.test"} {
		w = h.call("GET", other+"shared", map[string]string{"Origin": origin, "Referer": origin + "/"})
		if got := w.Header().Get("Access-Control-Allow-Origin"); got != allowed || strings.Contains(w.Body.String(), "localhost") {
			t.Errorf("shared with %q, want %q: %s", got, allowed, w.Body)
		}
	}

	w = h.call("GET", base+"/inside", nil)
	if to := w.Header().Get("Location"); w.Code != http.StatusFound || !strings.HasPrefix(to, "http://web") || strings.HasPrefix(to, base) || !strings.HasSuffix(to, ".localhost:1234/next?a=1") {
		t.Errorf("redirect: %d %s", w.Code, to)
	}
	if w = h.call("GET", base+"/outside", nil); w.Code != http.StatusBadGateway || w.Header().Get("Location") != "" {
		t.Errorf("followed a redirect outside the list: %d %v", w.Code, w.Header())
	}

	w = h.call("GET", base+webViewScript, nil)
	if body := w.Body.String(); !strings.Contains(body, `"shell":"`+h.origin+`"`) || !strings.Contains(body, `"sites":{"https://example.test":"http://web`) || strings.Contains(body, h.token) {
		t.Errorf("bridge script: %s", body)
	}
	// The page is still not the shell.
	if w = h.call("POST", h.origin+"/api/login", map[string]string{"X-Token": h.token, "Origin": base}); w.Code != http.StatusForbidden {
		t.Errorf("a web page used the API: %d", w.Code)
	}
}

func TestRealLocation(t *testing.T) {
	seen := func(name string) string { return "(globalThis.__wechatLocation?.(" + name + ")??" + name + ")" }
	for script, want := range map[string]string{
		`["https://a"].includes(location.origin)`:                        `["https://a"].includes(` + seen("location") + `.origin)`,
		`x=window.location.host+location.hostname`:                       `x=` + seen("window.location") + `.host+` + seen("location") + `.hostname`,
		`if(location.host==="a")b`:                                       `if(` + seen("location") + `.host==="a")b`,
		`location.protocol+"//"`:                                         seen("location") + `.protocol+"//"`,
		`location.host = "a"`:                                            `location.host = "a"`,
		`r.location.origin;mylocation.host;location.hosts;location.href`: `r.location.origin;mylocation.host;location.hosts;location.href`,
	} {
		if got := string(realLocation([]byte(script))); got != want {
			t.Errorf("%s: got %s, want %s", script, got, want)
		}
	}
	tag := `<script src="/a.js" integrity="sha256-x" crossorigin></script><link integrity="y">`
	if got := string(scriptHash.ReplaceAll([]byte(tag), []byte("$1"))); got != `<script src="/a.js" crossorigin></script><link integrity="y">` {
		t.Errorf("got %s", got)
	}
}
