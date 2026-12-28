package miniprogram

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"regexp"
	"strings"
	"sync"
)

// webViews serves the web pages a program shows in <web-view>. Such pages talk
// to the program through a bridge that WeChat adds to them, and a page on
// another server cannot be given one. So each server gets a local origin of its
// own with an unguessable name, and pages come through here with a bridge.
type webViews struct {
	sync.Mutex
	hosts map[string]string // local host, without the port, to server
	names map[string]string // the reverse
	jar   http.CookieJar    // for this run only
}

// webViewURL returns the local address of a page the program may show.
func (h *Host) webViewURL(address string) (string, error) {
	target, err := url.Parse(address)
	if err != nil || !allowedWebView(target, h.Program.WebDomains) {
		return "", errors.New("page is not in the program's web-view domain list")
	}
	h.web.Lock()
	defer h.web.Unlock()
	if h.web.jar == nil {
		h.web.jar, _ = cookiejar.New(nil)
		h.web.hosts, h.web.names = map[string]string{}, map[string]string{}
	}
	server := strings.ToLower(target.Host)
	name := h.web.names[server]
	if name == "" {
		name = "web" + strings.ToLower(rand.Text()) + ".localhost"
		h.web.hosts[name], h.web.names[server] = server, name
	}
	target.Scheme, target.Host = "http", name+h.port
	return target.String(), nil
}

// webViewSites maps the listed servers to their local origins, so that a page
// can reach the program's other servers. Those still decide which origins may
// read their replies.
func (h *Host) webViewSites() map[string]string {
	sites := map[string]string{}
	for _, domain := range h.Program.WebDomains {
		if !strings.Contains(domain, "://") {
			domain = "https://" + domain
		}
		target, err := url.Parse(domain)
		if err != nil {
			continue
		}
		if local, err := h.webViewURL("https://" + target.Hostname() + "/"); err == nil {
			sites["https://"+strings.ToLower(target.Hostname())] = strings.TrimSuffix(local, "/")
		}
	}
	return sites
}

// webViewRemote turns a local web-view address back into the real one.
func (h *Host) webViewRemote(address string) string {
	if target, err := url.Parse(address); err == nil && target.Scheme == "http" {
		if server := h.webViewServer(target.Host); server != "" {
			target.Scheme, target.Host = "https", server
			return target.String()
		}
	}
	return ""
}

// webViewServer returns the server behind a local host, or "".
func (h *Host) webViewServer(host string) string {
	h.web.Lock()
	defer h.web.Unlock()
	return h.web.hosts[strings.TrimSuffix(host, h.port)]
}

// allowedWebView applies the list the program registered, which covers
// subdomains too.
func allowedWebView(target *url.URL, domains []string) bool {
	if target.Scheme != "https" || target.User != nil || target.Port() != "" && target.Port() != "443" {
		return false
	}
	host := strings.ToLower(target.Hostname())
	for _, domain := range domains {
		_, rest, ok := strings.Cut(domain, "://")
		if !ok {
			rest = domain
		}
		domain, _, _ = strings.Cut(strings.ToLower(rest), "/")
		domain = strings.TrimSuffix(domain, ":443")
		if domain != "" && (host == domain || strings.HasSuffix(host, "."+domain)) {
			return true
		}
	}
	return false
}

const webViewScript = "/.wechat/webview.js"

var (
	// The bridge goes in front of the page's own scripts.
	webViewHeads = []*regexp.Regexp{regexp.MustCompile(`(?i)<head(\s[^>]*)?>`), regexp.MustCompile(`(?i)<html(\s[^>]*)?>`), regexp.MustCompile(`(?i)<!doctype[^>]*>`)}
	// Not passed on in either direction, or replaced below.
	webViewDrops = []string{"Connection", "Keep-Alive", "Proxy-Authenticate", "Proxy-Authorization", "Proxy-Connection", "Te", "Trailer", "Transfer-Encoding", "Upgrade",
		"Accept-Encoding", "Cookie", "Set-Cookie", "Origin", "Referer", "User-Agent", "Location", "Content-Length",
		"Content-Security-Policy", "Content-Security-Policy-Report-Only", "X-Frame-Options", "Strict-Transport-Security", "Clear-Site-Data",
		"Cross-Origin-Opener-Policy", "Cross-Origin-Embedder-Policy", "Cross-Origin-Resource-Policy"}
)

func (h *Host) webViewAgent() string { return userAgent + " miniProgram/" + h.Program.AppID }

func copyWebHeader(to, from http.Header) {
	for key, values := range from {
		if !strings.HasPrefix(key, "Sec-") {
			to[key] = values
		}
	}
	for _, key := range webViewDrops {
		to.Del(key)
	}
}

func (h *Host) serveWebView(w http.ResponseWriter, r *http.Request, server string) {
	remote := "https://" + server
	header := w.Header()
	// Pages expect a browser's defaults, not the ones for our own files.
	header.Del("X-Content-Type-Options")
	header.Del("Referrer-Policy")
	policy := "frame-ancestors " + h.origin + " http://*.localhost" + h.port
	header.Set("Content-Security-Policy", policy)
	if r.URL.Path == webViewScript {
		settings, _ := json.Marshal(map[string]any{"remote": remote, "sites": h.webViewSites(), "shell": h.origin, "agent": h.webViewAgent()})
		script, _ := web.ReadFile("web/webview.js")
		h.write(w, webViewScript, fmt.Appendf(nil, "(%s)(%s);", bytes.TrimSuffix(bytes.TrimSpace(script), []byte(";")), settings))
		return
	}
	request, err := http.NewRequestWithContext(r.Context(), r.Method, remote+r.URL.RequestURI(), http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	request.ContentLength = r.ContentLength
	if r.ContentLength == 0 {
		request.Body = http.NoBody
	}
	copyWebHeader(request.Header, r.Header)
	request.Header.Set("User-Agent", h.webViewAgent())
	request.Header.Set("Referer", cmp.Or(h.webViewRemote(r.Referer()), remote+"/"))
	origin := cmp.Or(h.webViewRemote(r.Header.Get("Origin")), r.Header.Get("Origin"))
	if origin != "" {
		request.Header.Set("Origin", origin)
	}
	// The browser has the cookies that scripts can see; the jar has them all.
	sent := map[string]bool{}
	for _, cookie := range r.Cookies() {
		sent[cookie.Name] = true
		request.AddCookie(cookie)
	}
	for _, cookie := range h.web.jar.Cookies(request.URL) {
		if !sent[cookie.Name] {
			request.AddCookie(cookie)
		}
	}
	client := *h.client
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	response, err := client.Do(request)
	if err != nil {
		http.Error(w, "could not load "+server, http.StatusBadGateway)
		return
	}
	defer response.Body.Close()
	cookies := response.Cookies()
	h.web.jar.SetCookies(request.URL, cookies)
	copyWebHeader(header, response.Header)
	header.Set("Content-Security-Policy", policy)
	for _, cookie := range cookies {
		if !cookie.HttpOnly {
			cookie.Domain, cookie.Secure, cookie.SameSite, cookie.Partitioned = "", true, http.SameSiteNoneMode, true
			http.SetCookie(w, cookie)
		}
	}
	if origin != "" && header.Get("Access-Control-Allow-Origin") == origin {
		header.Set("Access-Control-Allow-Origin", r.Header.Get("Origin"))
	}
	if location := response.Header.Get("Location"); location != "" {
		next, err := request.URL.Parse(location)
		if err == nil {
			location, err = h.webViewURL(next.String())
		}
		if err != nil {
			http.Error(w, "redirected to a page outside the program's web-view domain list", http.StatusBadGateway)
			return
		}
		header.Set("Location", location)
	}
	kind, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	page := kind == "text/html"
	if !page && !strings.HasSuffix(kind, "/javascript") && !strings.HasSuffix(kind, "/x-javascript") || r.Method == http.MethodHead {
		w.WriteHeader(response.StatusCode)
		_, _ = io.Copy(w, response.Body)
		return
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err != nil || len(body) > maxBody {
		http.Error(w, "could not read the page from "+server, http.StatusBadGateway)
		return
	}
	body = realLocation(body)
	if page {
		body = addWebViewScript(scriptHash.ReplaceAll(body, []byte("$1")))
	}
	w.WriteHeader(response.StatusCode)
	_, _ = w.Write(body)
}

var (
	locationRead = regexp.MustCompile(`(^|[^\w$.])((?:(?:window|self|globalThis|document)\.)?location)\.(?:origin|protocol|hostname|host)\b`)
	assignment   = regexp.MustCompile(`^\s*=[^=]`)
	// Scripts no longer match the hashes that their page lists.
	scriptHash = regexp.MustCompile(`(?i)(<script\b[^>]*?)\s+integrity\s*=\s*(?:"[^"]*"|'[^']*'|[^\s>]+)`)
)

// realLocation makes scripts that ask which site they are on see the real one.
// Browsers do not let webview.js replace location itself.
func realLocation(script []byte) []byte {
	var out []byte
	last := 0
	for _, at := range locationRead.FindAllSubmatchIndex(script, -1) {
		if assignment.Match(script[at[1]:min(len(script), at[1]+64)]) {
			continue
		}
		name := script[at[4]:at[5]]
		out = append(out, script[last:at[4]]...)
		out = fmt.Appendf(out, "(globalThis.__wechatLocation?.(%s)??%s)", name, name)
		last = at[5]
	}
	return append(out, script[last:]...)
}

func addWebViewScript(page []byte) []byte {
	at := 0
	for _, head := range webViewHeads {
		if found := head.FindIndex(page); found != nil {
			at = found[1]
			break
		}
	}
	return bytes.Join([][]byte{page[:at], []byte(`<script src="` + webViewScript + `"></script>`), page[at:]}, nil)
}
