package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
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
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/gofrs/flock"
	"github.com/kevmo314/wechat-cli/internal/native"
)

//go:embed web/miniprogram
var miniProgramWeb embed.FS

const (
	maxMiniProgramBody    = 32 * 1024 * 1024
	maxMiniProgramStorage = 16 * 1024 * 1024
	miniProgramAgent      = "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Version/4.0 Chrome/130.0.0.0 Mobile Safari/537.36 MicroMessenger/8.0.55 MiniProgramEnv/android"
)

// miniProgramHost runs one mini program for one browser. The program's code
// lives in sandboxed frames that can read only assets; the shell page holds
// the token and is the only caller of the API.
type miniProgramHost struct {
	program      native.MiniProgram
	app, library map[string][]byte
	config       map[string]any
	system       map[string]any
	location     map[string]float64
	// The program has its own origin, so the browser keeps it out of the shell.
	origin, appOrigin string
	token, asset      string
	login             func(context.Context) (string, error)
	client            *http.Client
	jar               miniProgramJar
}

func runMiniProgram(ctx context.Context, s nativeStore, args []string) error {
	f := flags("miniprogram run")
	app := f.String("app", "", "AppID or username")
	page := f.String("page", "", "page path inside the mini program")
	location := f.String("location", "", "LAT,LNG to report to the program (GCJ-02); not shared by default")
	jarPath := f.String("jar", filepath.Join(s.dir, "miniprograms.json"), "file that keeps programs' saved data and sign-ins, like a cookie jar")
	noLogin := f.Bool("no-login", false, "do not let the program sign in as you")
	noOpen := f.Bool("no-open", false, "print the address without opening a browser")
	if err := parse(f, args); err != nil {
		return err
	}
	if *app == "" {
		return errors.New("--app is required")
	}
	place, err := parseMiniProgramLocation(*location)
	if err != nil {
		return err
	}
	jar, err := openMiniProgramJar(*jarPath)
	if err != nil {
		return err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	cache = filepath.Join(cache, "wechat-cli", "miniprograms")
	var program native.MiniProgram
	var address, libraryAddress, libraryMD5 string
	err = withNativeSession(ctx, s, func(session *native.Session, account *native.Account) error {
		var err error
		if program, err = session.MiniProgramInfo(ctx, account, *app); err != nil {
			return err
		}
		if libraryAddress, libraryMD5, err = session.MiniProgramLaunch(ctx, account, program); err != nil {
			return err
		}
		address, err = session.MiniProgramPackageURL(ctx, account, program)
		return err
	})
	if err != nil {
		return err
	}
	h := &miniProgramHost{program: program, location: place, jar: jar, client: miniProgramClient(program.RequestDomains)}
	if h.app, err = loadMiniProgramPackage(ctx, cache, address, program.PackageMD5); err != nil {
		return err
	}
	if h.library, err = loadMiniProgramPackage(ctx, cache, libraryAddress, libraryMD5); err != nil {
		return fmt.Errorf("base library: %w", err)
	}
	if !*noLogin {
		h.login = func(ctx context.Context) (code string, err error) {
			err = withNativeSession(ctx, s, func(session *native.Session, account *native.Account) error {
				code, err = session.MiniProgramLogin(ctx, account, program.AppID)
				return err
			})
			return code, err
		}
	}
	if err = h.configure(*page); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	h.listenAt(listener.Addr().(*net.TCPAddr).Port)
	server := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	link := h.origin + "/#" + h.token
	fmt.Printf("%s is running at %s\nPress Ctrl+C to stop.\n", oneLine(program.Name), link)
	if !*noOpen {
		if err = openBrowser(link); err != nil {
			fmt.Fprintln(os.Stderr, "could not open a browser; open the address above yourself")
		}
	}
	if err = server.Serve(listener); errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func (h *miniProgramHost) listenAt(port int) {
	h.origin = fmt.Sprintf("http://127.0.0.1:%d", port)
	h.appOrigin = fmt.Sprintf("http://%s.localhost:%d", h.program.AppID, port)
	h.token, h.asset = rand.Text(), rand.Text()
}

func parseMiniProgramLocation(value string) (map[string]float64, error) {
	if value == "" {
		return nil, nil
	}
	latitude, longitude, ok := strings.Cut(value, ",")
	lat, err1 := strconv.ParseFloat(strings.TrimSpace(latitude), 64)
	lng, err2 := strconv.ParseFloat(strings.TrimSpace(longitude), 64)
	if !ok || err1 != nil || err2 != nil || !(lat >= -90 && lat <= 90 && lng >= -180 && lng <= 180) {
		return nil, errors.New("--location must be LAT,LNG")
	}
	return map[string]float64{"latitude": lat, "longitude": lng}, nil
}

// loadMiniProgramPackage keeps packages by checksum, so each is fetched once.
func loadMiniProgramPackage(ctx context.Context, cache, address, checksum string) (map[string][]byte, error) {
	if raw, err := hex.DecodeString(checksum); err != nil || len(raw) != md5.Size {
		return nil, errors.New("WeChat returned an unexpected package checksum")
	}
	name := filepath.Join(cache, strings.ToLower(checksum)+".wxapkg")
	data, err := os.ReadFile(name)
	if sum := md5.Sum(data); err != nil || hex.EncodeToString(sum[:]) != strings.ToLower(checksum) {
		if data, err = downloadMiniProgram(ctx, address, strings.ToLower(checksum)); err != nil {
			return nil, err
		}
		if err = os.MkdirAll(cache, 0700); err != nil {
			return nil, err
		}
		if err = os.WriteFile(name, data, 0600); err != nil {
			return nil, err
		}
	}
	return native.ReadMiniProgramPackage(data)
}

// miniProgramJar is the path of one JSON file with a section for each AppID, as
// a cookie jar has for each domain. It holds what programs save on a phone,
// including their own sign-ins, but never the WeChat session.
type miniProgramJar string

func openMiniProgramJar(path string) (miniProgramJar, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// Write through a link, so that saving does not replace it.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	jar := miniProgramJar(path)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return jar, err
	}
	_, err = jar.read()
	return jar, err
}

func (j miniProgramJar) read() (map[string]map[string]json.RawMessage, error) {
	programs := map[string]map[string]json.RawMessage{}
	data, err := os.ReadFile(string(j))
	if errors.Is(err, os.ErrNotExist) {
		return programs, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &programs); err != nil || programs == nil {
		return nil, fmt.Errorf("%s is not a mini program jar", j)
	}
	for app := range programs {
		if !native.IsMiniProgramAppID(app) {
			return nil, fmt.Errorf("%s is not a mini program jar", j)
		}
	}
	return programs, nil
}

// set saves one value, or removes it when value is empty or null. It rereads
// the file under a lock, so programs running at once keep each other's data.
func (j miniProgramJar) set(app, key string, value json.RawMessage) error {
	lock := flock.New(string(j) + ".lock")
	if err := lock.Lock(); err != nil {
		return err
	}
	defer lock.Close()
	programs, err := j.read()
	if err != nil {
		return err
	}
	if len(value) == 0 || string(value) == "null" {
		delete(programs[app], key)
	} else {
		if programs[app] == nil {
			programs[app] = map[string]json.RawMessage{}
		}
		programs[app][key] = value
	}
	size := 0
	for name, saved := range programs[app] {
		size += len(name) + len(saved)
	}
	if size > maxMiniProgramStorage {
		return errors.New("mini program storage is full")
	}
	return nativeStore{filepath.Dir(string(j))}.save(filepath.Base(string(j)), programs)
}

func (h *miniProgramHost) configure(page string) error {
	if err := json.Unmarshal(h.app["app-config.json"], &h.config); err != nil {
		return errors.New("mini program has no readable app-config.json")
	}
	if h.app["app-service.js"] == nil || h.app["page-frame.html"] == nil {
		return errors.New("this mini program's package layout is not supported")
	}
	entry, _ := h.config["entryPagePath"].(string)
	entry, search, _ := strings.Cut(strings.TrimPrefix(cmp.Or(page, entry), "/"), "?")
	values, _ := url.ParseQuery(search)
	query := map[string]string{}
	for key := range values {
		query[key] = values.Get(key)
	}
	insets := map[string]any{"left": 0, "right": 390, "top": 47, "bottom": 810, "width": 390, "height": 763}
	h.system = map[string]any{
		"brand": "Google", "model": "Pixel 8", "system": "Android 14", "platform": "android", "language": "zh_CN", "version": "8.0.55", "SDKVersion": "3.17.6",
		"screenWidth": 390, "screenHeight": 844, "windowWidth": 390, "windowHeight": 844, "pixelRatio": 3, "devicePixelRatio": 3, "statusBarHeight": 47,
		"fontSizeSetting": 16, "benchmarkLevel": 30, "theme": "light", "deviceOrientation": "portrait", "safeArea": insets,
		"locationEnabled": h.location != nil, "wifiEnabled": true, "bluetoothEnabled": false, "locationAuthorized": h.location != nil, "host": map[string]any{"env": "WeChat", "appId": ""},
	}
	launch := map[string]any{"path": strings.TrimSuffix(entry, ".html"), "query": query, "scene": 1001, "mode": "default", "referrerInfo": map[string]any{}, "apiCategory": "default"}
	maps.Copy(h.config, h.system)
	maps.Copy(h.config, map[string]any{
		"appLaunchInfo": launch, "appType": 0, "debug": false, "envVersion": "release", "clientVersion": 0x28003758, "convertRpxToVw": true,
		"accountInfo":    map[string]any{"appId": h.program.AppID, "nickname": h.program.Name, "icon": h.program.Icon},
		"appContactInfo": map[string]any{}, "wxAppInfo": map[string]any{}, "env": map[string]any{"USER_DATA_PATH": "wxfile://usr"}, "expt": map[string]any{}, "isFirstPage": true, "preload": false,
	})
	return nil
}

func (h *miniProgramHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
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
	header.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'self'; img-src data:; frame-src "+h.appOrigin+"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	data, _ := miniProgramWeb.ReadFile("web/miniprogram/" + name)
	h.write(w, name, data)
}

func (h *miniProgramHost) write(w http.ResponseWriter, name string, data []byte) {
	w.Header().Set("Content-Type", cmp.Or(mime.TypeByExtension(path.Ext(name)), "application/octet-stream"))
	_, _ = w.Write(data)
}

// serveAsset serves the untrusted frames. They have an origin of their own, and
// the policy lets them connect to nothing but these assets.
func (h *miniProgramHost) serveAsset(w http.ResponseWriter, r *http.Request, name string) {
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
		data, _ = miniProgramWeb.ReadFile("web/miniprogram/" + name)
	case folder == "lib":
		data = h.library[file]
	case folder == "app":
		data = h.app[file]
	}
	if data == nil {
		http.NotFound(w, r)
		return
	}
	h.write(w, name, data)
}

// page builds one screen: our bridge, WeChat's library, the program's
// templates, then the code that starts this page.
func (h *miniProgramHost) page(name string) []byte {
	start := h.app[name+".html"]
	if start == nil {
		return nil
	}
	frame := h.app["page-frame.html"]
	if _, rest, ok := bytes.Cut(frame, []byte("<head>")); ok {
		frame = rest
	}
	// The package's own policy is written for WeChat's origin; ours replaces it.
	frame = bytes.Replace(frame, []byte(`http-equiv="Content-Security-Policy"`), []byte(`name="original-policy"`), 1)
	body, tail, _ := bytes.Cut(frame, []byte("</body>"))
	head := `<!DOCTYPE html><html lang="zh-CN"><head><style>::-webkit-scrollbar{display:none}</style><script src="config.js"></script><script src="bridge.js"></script><script src="view.js"></script><script src="lib/WAWebview.js"></script><base href="app/` + name + `">`
	return slices.Concat([]byte(head), body, start, tail)
}

func (h *miniProgramHost) serveAPI(w http.ResponseWriter, r *http.Request, name string) {
	origin := r.Header.Get("Origin")
	if r.Method != http.MethodPost || origin != h.origin || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(h.token)) != 1 {
		http.Error(w, "open the address printed by wechat miniprogram run", http.StatusForbidden)
		return
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxMiniProgramBody))
	var result any = struct{}{}
	var err error
	switch name {
	case "start":
		var saved map[string]map[string]json.RawMessage
		if saved, err = h.jar.read(); err != nil {
			break
		}
		result = map[string]any{"name": h.program.Name, "version": h.program.Version, "config": h.config, "base": h.appOrigin + "/" + h.asset + "/", "storage": saved[h.program.AppID], "location": h.location, "login": h.login != nil}
	case "login":
		if h.login == nil {
			err = errors.New("sign-in is turned off")
			break
		}
		var code string
		code, err = h.login(r.Context())
		result = map[string]string{"code": code}
	case "storage":
		var body struct {
			Key   string
			Value json.RawMessage
		}
		if err = decoder.Decode(&body); err == nil {
			err = h.jar.set(h.program.AppID, body.Key, body.Value)
		}
	case "request":
		var body miniProgramCall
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

type miniProgramCall struct {
	URL, Method string
	Header      map[string]any
	Text        string
	Bytes       []byte
	Timeout     int
}
type miniProgramReply struct {
	StatusCode int               `json:"statusCode"`
	Header     map[string]string `json:"header"`
	Cookies    []string          `json:"cookies"`
	Body       []byte            `json:"body"`
}

// allowedMiniProgramURL applies the server list the program registered.
func allowedMiniProgramURL(target *url.URL, domains []string) bool {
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

func miniProgramClient(domains []string) *http.Client {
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
			if len(via) > 5 || !allowedMiniProgramURL(r.URL, domains) {
				return errors.New("redirected to a server outside the program's list")
			}
			return nil
		},
	}
}

func (h *miniProgramHost) request(ctx context.Context, call miniProgramCall) (miniProgramReply, error) {
	var reply miniProgramReply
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
	if !allowedMiniProgramURL(request.URL, h.program.RequestDomains) {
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
	request.Header.Set("User-Agent", miniProgramAgent)
	request.Header.Set("Referer", fmt.Sprintf("https://servicewechat.com/%s/%d/page-frame.html", h.program.AppID, h.program.Version))
	response, err := h.client.Do(request)
	if err != nil {
		return reply, err
	}
	defer response.Body.Close()
	if reply.Body, err = io.ReadAll(io.LimitReader(response.Body, maxMiniProgramBody+1)); err != nil {
		return reply, err
	}
	if len(reply.Body) > maxMiniProgramBody {
		return reply, errors.New("response is too large")
	}
	reply.StatusCode, reply.Cookies, reply.Header = response.StatusCode, response.Header.Values("Set-Cookie"), map[string]string{}
	for key, values := range response.Header {
		reply.Header[key] = strings.Join(values, ",")
	}
	return reply, nil
}
