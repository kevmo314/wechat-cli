package main

import (
	"cmp"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kevmo314/wechat-cli/internal/native"
)

const (
	maxMiniProgramPackage = 64 * 1024 * 1024
	miniProgramUsage      = `Usage: wechat miniprogram COMMAND [OPTIONS]

  search --query TEXT [--limit 20] [--json]   Search mini programs
  recent [--limit 10] [--json]                List recently used mini programs
  info   --app APP [--json]                   Show details and the servers it calls
  open   --app APP [--to ID] [--page PATH]    Send a card to tap on your phone
  run    --app APP [--jar FILE] [--no-login]  Run it in your browser
  login  --app APP                            Print a single-use wx.login code
  fetch  --app APP --output DIR               Download and unpack its code

APP is an AppID (wx…) or username (gh_…@app).
`
)

// withNativeSession runs requests under the state lock, then saves the session.
func withNativeSession(ctx context.Context, s nativeStore, run func(*native.Session, *native.Account) error) error {
	lock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	state, err := s.state()
	if err != nil {
		return err
	}
	if state.Account == nil {
		return errors.New("not logged in; run wechat login")
	}
	session, err := native.Connect(ctx, state.Account.Host)
	if err != nil {
		return err
	}
	defer session.Close()
	if err = run(session, state.Account); err != nil {
		return err
	}
	return s.save("state.json", state)
}

func miniProgramCommand(ctx context.Context, s nativeStore, args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" || args[0] == "-h" {
		fmt.Print(miniProgramUsage)
		return nil
	}
	command := args[0]
	if command == "run" {
		return runMiniProgram(ctx, s, args[1:])
	}
	f := flags("miniprogram " + command)
	var query, app, to, page, output string
	var limit int
	var asJSON bool
	switch command {
	case "search":
		f.StringVar(&query, "query", "", "text to search for")
		f.IntVar(&limit, "limit", 20, "maximum results")
		f.BoolVar(&asJSON, "json", false, "print one JSON object per line")
	case "recent":
		f.IntVar(&limit, "limit", 10, "maximum results; each needs one lookup")
		f.BoolVar(&asJSON, "json", false, "print one JSON object per line")
	case "info", "open", "login", "fetch":
		f.StringVar(&app, "app", "", "AppID or username")
	default:
		return fmt.Errorf("unknown miniprogram command %q; use wechat miniprogram --help", command)
	}
	switch command {
	case "info":
		f.BoolVar(&asJSON, "json", false, "print JSON")
	case "open":
		f.StringVar(&to, "to", "filehelper", "chat that receives the card; File Transfer by default")
		f.StringVar(&page, "page", "", "page path inside the mini program")
	case "fetch":
		f.StringVar(&output, "output", "", "new directory for the unpacked code")
	}
	if err := parse(f, args[1:]); err != nil {
		return err
	}
	switch command {
	case "search", "recent":
		if limit < 1 || limit > 100 {
			return errors.New("limit must be between 1 and 100")
		}
		if command == "search" && strings.TrimSpace(query) == "" {
			return errors.New("--query is required")
		}
	default:
		if app == "" {
			return errors.New("--app is required")
		}
	}
	if command == "fetch" {
		if output == "" {
			return errors.New("--output is required")
		}
		if _, err := os.Lstat(output); !errors.Is(err, os.ErrNotExist) {
			return errors.New("--output must not exist yet")
		}
	}

	var programs []native.MiniProgram
	var code, address string
	err := withNativeSession(ctx, s, func(session *native.Session, account *native.Account) error {
		var err error
		switch command {
		case "search":
			programs, err = searchMiniPrograms(limit, func(page native.MiniProgramPage) (native.MiniProgramPage, error) {
				return session.SearchMiniPrograms(ctx, account, query, page)
			})
			return err
		case "recent":
			recent, err := session.RecentMiniPrograms(ctx, account)
			if err != nil {
				return err
			}
			for _, item := range recent[:min(limit, len(recent))] {
				// A removed program has no details, but was still used.
				if program, err := session.MiniProgramInfo(ctx, account, item.Username); err == nil {
					program.LastUsed = item.LastUsed
					item = program
				} else if ctx.Err() != nil {
					return ctx.Err()
				}
				programs = append(programs, item)
			}
			return nil
		}
		program, err := session.MiniProgramInfo(ctx, account, app)
		if err != nil {
			return err
		}
		programs = append(programs, program)
		switch command {
		case "open":
			message, err := session.SendMiniProgram(ctx, account, to, program, page)
			if err != nil {
				return err
			}
			if err = s.journal(nativeJournal{Owner: account.Username, Messages: []native.Message{message}}); err != nil {
				return fmt.Errorf("accepted by WeChat, but archiving failed: %w", err)
			}
		case "login":
			code, err = session.MiniProgramLogin(ctx, account, program.AppID)
		case "fetch":
			address, err = session.MiniProgramPackageURL(ctx, account, program)
		}
		return err
	})
	if err != nil {
		return err
	}
	switch command {
	case "open":
		fmt.Printf("Sent a card for %s to %s. Tap it on your phone to open it.\n", oneLine(programs[0].Name), to)
	case "login":
		fmt.Println(code)
	case "fetch":
		data, err := downloadMiniProgram(ctx, address, programs[0].PackageMD5)
		if err != nil {
			return err
		}
		files, err := native.ReadMiniProgramPackage(data)
		if err != nil {
			return err
		}
		if err = unpackMiniProgram(files, output); err != nil {
			return err
		}
		fmt.Printf("Unpacked %d files of %s version %d into %s\n", len(files), oneLine(programs[0].Name), programs[0].Version, output)
	default:
		for _, program := range programs {
			if asJSON {
				if err := json.NewEncoder(os.Stdout).Encode(program); err != nil {
					return err
				}
			} else {
				printMiniProgram(program, command == "info")
			}
		}
	}
	return nil
}

func searchMiniPrograms(limit int, next func(native.MiniProgramPage) (native.MiniProgramPage, error)) ([]native.MiniProgram, error) {
	var result []native.MiniProgram
	seen := map[string]bool{}
	var page native.MiniProgramPage
	for {
		previous := page.Offset
		var err error
		if page, err = next(page); err != nil {
			return nil, err
		}
		added := false
		for _, program := range page.Programs {
			if !seen[program.AppID] {
				seen[program.AppID] = true
				added = true
				if result = append(result, program); len(result) == limit {
					return result, nil
				}
			}
		}
		if !page.More || !added || page.Offset <= previous {
			return result, nil
		}
	}
}

func printMiniProgram(program native.MiniProgram, full bool) {
	fmt.Printf("%s  %s", cmp.Or(program.AppID, program.Username), oneLine(program.Name))
	if program.Owner != "" {
		fmt.Printf("  (%s)", oneLine(program.Owner))
	}
	if program.LastUsed > 0 {
		fmt.Printf("  last used %s", time.Unix(int64(program.LastUsed), 0).Format("2006-01-02 15:04"))
	}
	fmt.Println()
	if program.Description != "" {
		fmt.Println("    " + oneLine(program.Description))
	}
	if full {
		fmt.Printf("    username: %s\n    version: %d\n", oneLine(program.Username), program.Version)
		for _, domain := range program.RequestDomains {
			fmt.Println("    calls: " + oneLine(domain))
		}
	}
}

func miniProgramPackageHost(address *url.URL) bool {
	host := address.Hostname()
	return address.Scheme == "https" && address.User == nil && (host == "res.servicewechat.com" || strings.HasSuffix(host, ".qq.com") || strings.HasSuffix(host, ".qq.com.cn"))
}

func downloadMiniProgram(ctx context.Context, address, checksum string) ([]byte, error) {
	target, err := url.Parse(address)
	if err != nil || !miniProgramPackageHost(target) {
		return nil, errors.New("WeChat returned an unexpected package address")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || !miniProgramPackageHost(r.URL) {
			return errors.New("unexpected package redirect")
		}
		return nil
	}}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("package download returned HTTP %d", response.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxMiniProgramPackage+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxMiniProgramPackage {
		return nil, errors.New("package is too large")
	}
	if sum := md5.Sum(data); !strings.EqualFold(hex.EncodeToString(sum[:]), checksum) {
		return nil, errors.New("package does not match its published checksum")
	}
	return data, nil
}

// unpackMiniProgram writes a package into a new directory. It never runs it.
func unpackMiniProgram(files map[string][]byte, output string) error {
	if err := os.Mkdir(output, 0700); err != nil {
		return err
	}
	// Names come from the package; Root keeps them inside the directory.
	root, err := os.OpenRoot(output)
	if err != nil {
		return err
	}
	defer root.Close()
	for name, data := range files {
		name = filepath.FromSlash(name)
		if err = root.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		if err = root.WriteFile(name, data, 0600); err != nil {
			return err
		}
	}
	return nil
}
