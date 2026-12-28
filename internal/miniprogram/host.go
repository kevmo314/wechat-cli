// Package miniprogram runs WeChat mini programs in a browser.
package miniprogram

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

//go:embed web
var web embed.FS

const (
	maxBody    = 32 * 1024 * 1024
	maxStorage = 16 * 1024 * 1024
	userAgent  = "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/130.0.0.0 Mobile Safari/537.36 MicroMessenger/8.0.55 MiniProgramEnv/android"
)

// Options describe the program to run and what it may use.
type Options struct {
	Program wechat.MiniProgram
	// App and Library are the unpacked program and WeChat's base library.
	App, Library map[string][]byte
	// Page is the page to open, with an optional query; empty for the default.
	Page string
	// Location is reported to the program; nil refuses its requests.
	Location map[string]float64
	Jar      Jar
	// Login returns a wx.login code; nil turns sign-in off.
	Login func(context.Context) (string, error)
	// Phones lists the numbers the user can share; nil shares none.
	Phones func(context.Context) ([]wechat.MiniProgramPhone, error)
	// PhoneSession and ShowPaymentQR let the user pay with their phone. Nil
	// turns payments off.
	PhoneSession  func(context.Context) (string, error)
	ShowPaymentQR func(image []byte) error
}

// Host runs one mini program for one browser. The program's code lives in
// sandboxed frames that can read only assets; the shell page holds the token
// and is the only caller of the API.
type Host struct {
	Options
	config, system map[string]any
	// The program has its own origin, so the browser keeps it out of the shell.
	origin, appOrigin, port string
	token, asset            string
	client, phone           *http.Client
	web                     webViews
}

// New prepares a program without starting it.
func New(options Options) (*Host, error) {
	h := &Host{Options: options, client: newClient(options.Program.RequestDomains), phone: &http.Client{Timeout: time.Minute}}
	return h, h.configure()
}

// Serve runs the program on this machine until ctx ends. It calls ready with
// the private address to open in a browser.
func (h *Host) Serve(ctx context.Context, ready func(link string)) error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	h.listenAt(listener.Addr().(*net.TCPAddr).Port)
	server := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	ready(h.origin + "/#" + h.token)
	if err = server.Serve(listener); errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (h *Host) listenAt(port int) {
	h.port = fmt.Sprintf(":%d", port)
	h.origin = "http://127.0.0.1" + h.port
	h.appOrigin = "http://" + h.Program.AppID + ".localhost" + h.port
	h.token, h.asset = rand.Text(), rand.Text()
}

func (h *Host) configure() error {
	if err := json.Unmarshal(h.App["app-config.json"], &h.config); err != nil {
		return errors.New("mini program has no readable app-config.json")
	}
	if h.App["app-service.js"] == nil || h.App["page-frame.html"] == nil {
		return errors.New("this mini program's package layout is not supported")
	}
	entry, _ := h.config["entryPagePath"].(string)
	entry, search, _ := strings.Cut(strings.TrimPrefix(cmp.Or(h.Page, entry), "/"), "?")
	values, _ := url.ParseQuery(search)
	query := map[string]string{}
	for key := range values {
		query[key] = values.Get(key)
	}
	insets := map[string]any{"left": 0, "right": 390, "top": 24, "bottom": 844, "width": 390, "height": 820}
	h.system = map[string]any{
		"brand": "Google", "model": "Pixel 8", "system": "Android 14", "platform": "android", "language": "zh_CN", "version": "8.0.55", "SDKVersion": "3.17.6",
		"screenWidth": 390, "screenHeight": 844, "windowWidth": 390, "windowHeight": 844, "pixelRatio": 3, "devicePixelRatio": 3, "statusBarHeight": 24,
		"fontSizeSetting": 16, "benchmarkLevel": 30, "theme": "light", "deviceOrientation": "portrait", "safeArea": insets,
		"locationEnabled": h.Location != nil, "wifiEnabled": true, "bluetoothEnabled": false, "locationAuthorized": h.Location != nil, "host": map[string]any{"env": "WeChat", "appId": ""},
	}
	launch := map[string]any{"path": strings.TrimSuffix(entry, ".html"), "query": query, "scene": 1001, "mode": "default", "referrerInfo": map[string]any{}, "apiCategory": "default"}
	maps.Copy(h.config, h.system)
	maps.Copy(h.config, map[string]any{
		"appLaunchInfo": launch, "appType": 0, "debug": false, "envVersion": "release", "clientVersion": 0x28003758,
		"accountInfo":    map[string]any{"appId": h.Program.AppID, "nickname": h.Program.Name, "icon": h.Program.Icon},
		"appContactInfo": map[string]any{}, "wxAppInfo": map[string]any{}, "env": map[string]any{"USER_DATA_PATH": "wxfile://usr"}, "expt": map[string]any{}, "isFirstPage": true, "preload": false,
	})
	return nil
}

func (h *Host) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("Cache-Control", "no-store")
	// Refusing other host names stops DNS rebinding.
	switch "http://" + r.Host {
	case h.appOrigin:
		if name, ok := strings.CutPrefix(r.URL.Path, "/"+h.asset+"/"); ok && r.Method == http.MethodGet {
			h.serveAsset(w, r, name)
			return
		}
		http.NotFound(w, r)
		return
	case h.origin:
	default:
		if server := h.webViewServer(r.Host); server != "" {
			h.serveWebView(w, r, server)
			return
		}
		http.Error(w, "unknown host", http.StatusForbidden)
		return
	}
	if name, ok := strings.CutPrefix(r.URL.Path, "/api/"); ok {
		h.serveAPI(w, r, name)
		return
	}
	if r.Method != http.MethodGet {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	if name != "index.html" && name != "shell.js" && name != "shell.css" {
		http.NotFound(w, r)
		return
	}
	header.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src data:; frame-src "+h.appOrigin+" http://*.localhost"+h.port+"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	data, _ := web.ReadFile("web/" + name)
	h.write(w, name, data)
}

func (h *Host) write(w http.ResponseWriter, name string, data []byte) {
	w.Header().Set("Content-Type", cmp.Or(mime.TypeByExtension(path.Ext(name)), "application/octet-stream"))
	_, _ = w.Write(data)
}

// serveAsset serves the untrusted frames. They have an origin of their own, and
// the policy lets them connect to nothing but these assets.
func (h *Host) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
	base := h.appOrigin + "/" + h.asset + "/"
	w.Header().Set("Content-Security-Policy", "sandbox allow-scripts allow-same-origin; default-src 'none'; script-src "+base+" 'unsafe-inline' 'unsafe-eval'; frame-src 'none'; connect-src "+base+
		"; style-src 'unsafe-inline'; img-src "+base+" https: data: blob:; media-src https:; font-src https: data:; base-uri "+base+"; form-action 'none'; frame-ancestors "+h.origin+" "+h.appOrigin)
	var data []byte
	folder, file, _ := strings.Cut(name, "/")
	switch {
	case name == "config.js":
		config, _ := json.Marshal(h.config)
		system, _ := json.Marshal(h.system)
		data = fmt.Appendf(nil, "self.__wxConfig=%s;self.__systemInfo=%s;", config, system)
	case name == "view.html":
		data = h.page(r.URL.Query().Get("page"))
	case name == "bridge.js" || name == "view.js" || name == "service.js" || name == "service.html":
		data, _ = web.ReadFile("web/" + name)
	case folder == "lib":
		data = h.Library[file]
	case folder == "app":
		data = h.App[file]
	}
	if data == nil {
		http.NotFound(w, r)
		return
	}
	h.write(w, name, data)
}

// page builds one screen: our bridge, WeChat's library, the program's
// templates, then the code that starts this page.
func (h *Host) page(name string) []byte {
	start := h.App[name+".html"]
	if start == nil {
		return nil
	}
	frame := h.App["page-frame.html"]
	if _, rest, ok := bytes.Cut(frame, []byte("<head>")); ok {
		frame = rest
	}
	// The package's own policy is written for WeChat's origin; ours replaces it.
	frame = bytes.Replace(frame, []byte(`http-equiv="Content-Security-Policy"`), []byte(`name="original-policy"`), 1)
	body, tail, _ := bytes.Cut(frame, []byte("</body>"))
	head := `<!DOCTYPE html><html lang="zh-CN"><head><style>::-webkit-scrollbar{display:none}</style><script src="config.js"></script><script src="bridge.js"></script><script src="view.js"></script><script src="lib/WAWebview.js"></script><base href="app/` + name + `">`
	return slices.Concat([]byte(head), body, start, tail)
}

func (h *Host) serveAPI(w http.ResponseWriter, r *http.Request, name string) {
	origin := r.Header.Get("Origin")
	if r.Method != http.MethodPost || origin != h.origin || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(h.token)) != 1 {
		http.Error(w, "open the address printed by wechat miniprogram run", http.StatusForbidden)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	var result any = struct{}{}
	var err error
	switch name {
	case "start":
		var saved map[string]map[string]json.RawMessage
		if saved, err = h.Jar.read(); err != nil {
			break
		}
		result = map[string]any{"name": h.Program.Name, "version": h.Program.Version, "config": h.config, "base": h.appOrigin + "/" + h.asset + "/", "storage": saved[h.Program.AppID], "location": h.Location, "login": h.Login != nil, "pay": h.PhoneSession != nil}
	case "login":
		if h.Login == nil {
			err = errors.New("sign-in is turned off")
			break
		}
		var code string
		code, err = h.Login(r.Context())
		result = map[string]string{"code": code}
	case "phones":
		if h.Phones == nil {
			err = errors.New("sign-in is turned off")
			break
		}
		result, err = h.Phones(r.Context())
	case "pay":
		var args json.RawMessage
		if err = decoder.Decode(&args); err == nil {
			result, err = h.pay(r.Context(), args)
		}
	case "storage":
		var body struct {
			Key   string
			Value json.RawMessage
		}
		if err = decoder.Decode(&body); err == nil {
			err = h.Jar.set(h.Program.AppID, body.Key, body.Value)
		}
	case "webview":
		var body struct{ URL string }
		if err = decoder.Decode(&body); err == nil {
			body.URL, err = h.webViewURL(body.URL)
			result = map[string]string{"url": body.URL}
		}
	case "request":
		var body apiCall
		if err = decoder.Decode(&body); err == nil {
			result, err = h.request(r.Context(), body)
		}
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(result)
}

type apiCall struct {
	URL, Method string
	Header      map[string]any
	Text        string
	Bytes       []byte
	Timeout     int
	// Upload checks the program's list for files instead of the one for requests.
	Upload bool
}
type apiReply struct {
	StatusCode int               `json:"statusCode"`
	Header     map[string]string `json:"header"`
	Cookies    []string          `json:"cookies"`
	Body       []byte            `json:"body"`
}

// allowedURL applies the server list the program registered.
func allowedURL(target *url.URL, domains []string) bool {
	if target.Scheme != "https" || target.Host == "" || target.User != nil {
		return false
	}
	for _, domain := range domains {
		if !strings.Contains(domain, "://") {
			domain = "https://" + domain
		}
		if allowed, err := url.Parse(domain); err == nil && allowed.Scheme == "https" && strings.EqualFold(strings.TrimSuffix(allowed.Host, ":443"), strings.TrimSuffix(target.Host, ":443")) {
			return true
		}
	}
	return false
}

func newClient(domains []string) *http.Client {
	dialer := &net.Dialer{Timeout: 15 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		// A registered name must not be able to reach this machine or its network.
		target, err := netip.ParseAddrPort(address)
		if ip := target.Addr().Unmap(); err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() {
			return errors.New("private address refused")
		}
		return nil
	}}
	return &http.Client{
		Transport: &http.Transport{DialContext: dialer.DialContext, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 15 * time.Second, IdleConnTimeout: time.Minute},
		CheckRedirect: func(r *http.Request, via []*http.Request) error {
			if len(via) > 5 || !allowedURL(r.URL, domains) {
				return errors.New("redirected to a server outside the program's list")
			}
			return nil
		},
	}
}

func (h *Host) request(ctx context.Context, call apiCall) (apiReply, error) {
	var reply apiReply
	timeout := time.Minute
	if call.Timeout > 0 && call.Timeout < 60000 {
		timeout = time.Duration(call.Timeout) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	body := cmp.Or(call.Text, string(call.Bytes))
	request, err := http.NewRequestWithContext(ctx, strings.ToUpper(call.Method), call.URL, strings.NewReader(body))
	if err != nil {
		return reply, errors.New("invalid request")
	}
	domains := h.Program.RequestDomains
	if call.Upload {
		domains = h.Program.UploadDomains
	}
	if !allowedURL(request.URL, domains) {
		return reply, errors.New("url not in domain list")
	}
	for key, value := range call.Header {
		switch http.CanonicalHeaderKey(key) {
		case "Host", "Referer", "User-Agent", "Accept-Encoding", "Content-Length", "Connection", "Transfer-Encoding":
		default:
			if value != nil {
				request.Header.Set(key, fmt.Sprint(value))
			}
		}
	}
	request.Header.Set("User-Agent", userAgent)
	request.Header.Set("Referer", fmt.Sprintf("https://servicewechat.com/%s/%d/page-frame.html", h.Program.AppID, h.Program.Version))
	response, err := h.client.Do(request)
	if err != nil {
		return reply, err
	}
	defer response.Body.Close()
	if reply.Body, err = io.ReadAll(io.LimitReader(response.Body, maxBody+1)); err != nil {
		return reply, err
	}
	if len(reply.Body) > maxBody {
		return reply, errors.New("response is too large")
	}
	reply.StatusCode, reply.Cookies, reply.Header = response.StatusCode, response.Header.Values("Set-Cookie"), map[string]string{}
	for key, values := range response.Header {
		reply.Header[key] = strings.Join(values, ",")
	}
	return reply, nil
}
