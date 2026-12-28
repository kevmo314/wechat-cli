package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/kevmo314/wechat-cli/internal/miniprogram"
	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

const (
	miniProgramUsage = `Usage: wechat miniprogram COMMAND [OPTIONS]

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
func withNativeSession(ctx context.Context, s nativeStore, run func(*wechat.Session, *wechat.Account) error) error {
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
	session, err := wechat.Connect(ctx, state.Account.Host)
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

	var programs []wechat.MiniProgram
	var code, address string
	err := withNativeSession(ctx, s, func(session *wechat.Session, account *wechat.Account) error {
		var err error
		switch command {
		case "search":
			programs, err = searchMiniPrograms(limit, func(page wechat.MiniProgramPage) (wechat.MiniProgramPage, error) {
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
			if err = s.journal(nativeJournal{Owner: account.Username, Messages: []wechat.Message{message}}); err != nil {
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
		data, err := miniprogram.Download(ctx, address, programs[0].PackageMD5)
		if err != nil {
			return err
		}
		files, err := wechat.ReadMiniProgramPackage(data)
		if err != nil {
			return err
		}
		if err = miniprogram.Unpack(files, output); err != nil {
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

func searchMiniPrograms(limit int, next func(wechat.MiniProgramPage) (wechat.MiniProgramPage, error)) ([]wechat.MiniProgram, error) {
	var result []wechat.MiniProgram
	seen := map[string]bool{}
	var page wechat.MiniProgramPage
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

func printMiniProgram(program wechat.MiniProgram, full bool) {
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
		for _, domain := range program.UploadDomains {
			fmt.Println("    uploads to: " + oneLine(domain))
		}
		for _, domain := range program.WebDomains {
			fmt.Println("    shows: " + oneLine(domain))
		}
	}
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
	jar, err := miniprogram.OpenJar(*jarPath)
	if err != nil {
		return err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return err
	}
	cache = filepath.Join(cache, "wechat-cli", "miniprograms")
	var program wechat.MiniProgram
	var address, libraryAddress, libraryMD5 string
	err = withNativeSession(ctx, s, func(session *wechat.Session, account *wechat.Account) error {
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
	options := miniprogram.Options{Program: program, Page: *page, Location: place, Jar: jar}
	if options.App, err = miniprogram.Load(ctx, cache, address, program.PackageMD5); err != nil {
		return err
	}
	if options.Library, err = miniprogram.Load(ctx, cache, libraryAddress, libraryMD5); err != nil {
		return fmt.Errorf("base library: %w", err)
	}
	if !*noLogin {
		options.Login = func(ctx context.Context) (code string, err error) {
			err = withNativeSession(ctx, s, func(session *wechat.Session, account *wechat.Account) error {
				code, err = session.MiniProgramLogin(ctx, account, program.AppID)
				return err
			})
			return code, err
		}
		options.Phones = func(ctx context.Context) (phones []wechat.MiniProgramPhone, err error) {
			err = withNativeSession(ctx, s, func(session *wechat.Session, account *wechat.Account) error {
				phones, err = session.MiniProgramPhones(ctx, account, program.AppID)
				return err
			})
			return phones, err
		}
		options.PhoneSession = func(ctx context.Context) (id string, err error) {
			err = withNativeSession(ctx, s, func(session *wechat.Session, account *wechat.Account) error {
				id, err = session.MiniProgramPhoneSession(ctx, account, program.AppID)
				return err
			})
			return id, err
		}
		options.ShowPaymentQR = func(image []byte) error {
			payload, err := decodeQRImage(image)
			if err != nil {
				return err
			}
			return printQR(os.Stdout, "Scan this QR code in WeChat to review and pay "+oneLine(program.Name)+":", payload)
		}
	}
	host, err := miniprogram.New(options)
	if err != nil {
		return err
	}
	return host.Serve(ctx, func(link string) {
		fmt.Printf("%s is running at %s\nPress Ctrl+C to stop.\n", oneLine(program.Name), link)
		if !*noOpen && openBrowser(link) != nil {
			fmt.Fprintln(os.Stderr, "could not open a browser; open the address above yourself")
		}
	})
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
