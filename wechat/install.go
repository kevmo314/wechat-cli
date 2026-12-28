package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/kevmo314/wechat-cli/internal/native"
)

const (
	systemdUnit  = "wechat-cli.service"
	launchdLabel = "com.github.kevmo314.wechat-cli"
)

func daemonArguments(binary, dir, profile string, interval time.Duration) []string {
	return []string{binary, "--config-dir", dir, "--profile", profile, "daemon", "--interval", interval.String()}
}

func systemdQuote(value string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, `%`, `%%`, `$`, `$$`).Replace(value) + `"`
}

func systemdService(args []string) string {
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = systemdQuote(arg)
	}
	return `[Unit]
Description=WeChat CLI message archiver

[Service]
ExecStart=` + strings.Join(quoted, " ") + `
Restart=on-failure
RestartSec=30
UMask=0077

[Install]
WantedBy=default.target
`
}

func launchdPlist(args []string, log string) string {
	escape := func(value string) string {
		var b bytes.Buffer
		_ = xml.EscapeText(&b, []byte(value))
		return b.String()
	}
	var list strings.Builder
	for _, arg := range args {
		list.WriteString("    <string>" + escape(arg) + "</string>\n")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + launchdLabel + `</string>
  <key>ProgramArguments</key>
  <array>
` + list.String() + `  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <dict>
    <key>SuccessfulExit</key>
    <false/>
  </dict>
  <key>StandardErrorPath</key>
  <string>` + escape(log) + `</string>
</dict>
</plist>
`
}

func serviceFile() (string, error) {
	switch runtime.GOOS {
	case "linux":
		config, err := os.UserConfigDir()
		return filepath.Join(config, "systemd", "user", systemdUnit), err
	case "darwin":
		home, err := os.UserHomeDir()
		return filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"), err
	default:
		return "", fmt.Errorf("installing a background service is not supported on %s; run wechat daemon yourself", runtime.GOOS)
	}
}

func runTool(ctx context.Context, name string, args ...string) error {
	output, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s %s: %w: %s", name, strings.Join(args, " "), err, strings.TrimSpace(string(output)))
	}
	return nil
}

func launchdDomain() string { return fmt.Sprintf("gui/%d", os.Getuid()) }

// installedBinary is the path the service will run. Go deletes `go run`
// binaries when the command exits.
func installedBinary() (string, error) {
	path, err := os.Executable()
	if err != nil {
		return "", err
	}
	if path, err = filepath.EvalSymlinks(path); err != nil {
		return "", err
	}
	if strings.Contains(filepath.ToSlash(path), "/go-build") {
		return "", errors.New("build the binary with go build before running install; go run uses a temporary file")
	}
	return path, nil
}

func installCommand(ctx context.Context, store Store, s nativeStore, args []string) error {
	f := flags("install")
	interval := f.Duration("interval", defaultPollInterval, "time between polls")
	if err := parse(f, args); err != nil {
		return err
	}
	if err := checkPollInterval(*interval); err != nil {
		return err
	}
	path, err := serviceFile()
	if err != nil {
		return err
	}
	state, err := s.state()
	if err != nil {
		return err
	}
	if state.Account == nil {
		return errors.New("not logged in; run wechat login before install")
	}
	profile, err := native.NormalizeProfile(state.Account.Profile)
	if err != nil {
		return err
	}
	binary, err := installedBinary()
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(store.Dir)
	if err != nil {
		return err
	}
	arguments := daemonArguments(binary, dir, profile, *interval)
	log := filepath.Join(dir, "daemon.log")
	content := systemdService(arguments)
	if runtime.GOOS == "darwin" {
		content = launchdPlist(arguments, log)
	}
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	if err = os.WriteFile(path, []byte(content), 0644); err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		// Fails when no earlier version is loaded.
		_ = runTool(ctx, "launchctl", "bootout", launchdDomain()+"/"+launchdLabel)
		if err = runTool(ctx, "launchctl", "bootstrap", launchdDomain(), path); err != nil {
			return err
		}
		fmt.Printf("Installed %s for %s, polling every %s.\nLogs: %s\n", path, state.Account.Username, *interval, log)
		return nil
	}
	for _, command := range [][]string{{"daemon-reload"}, {"enable", systemdUnit}, {"restart", systemdUnit}} {
		if err = runTool(ctx, "systemctl", append([]string{"--user"}, command...)...); err != nil {
			return err
		}
	}
	fmt.Printf("Installed %s for %s, polling every %s.\nLogs: journalctl --user -u %s\n", path, state.Account.Username, *interval, systemdUnit)
	if !lingerEnabled(ctx) {
		fmt.Println("The service stops when you log out of this computer. To keep it running: loginctl enable-linger")
	}
	return nil
}

func lingerEnabled(ctx context.Context) bool {
	current, err := user.Current()
	if err != nil {
		return false
	}
	output, err := exec.CommandContext(ctx, "loginctl", "show-user", current.Username, "--property=Linger", "--value").Output()
	return err == nil && strings.TrimSpace(string(output)) == "yes"
}

func uninstallCommand(ctx context.Context, args []string) error {
	if err := parse(flags("uninstall"), args); err != nil {
		return err
	}
	path, err := serviceFile()
	if err != nil {
		return err
	}
	if _, err = os.Stat(path); errors.Is(err, os.ErrNotExist) {
		fmt.Println("The background service is not installed.")
		return nil
	} else if err != nil {
		return err
	}
	if runtime.GOOS == "darwin" {
		// Fails when the service is installed but not loaded.
		_ = runTool(ctx, "launchctl", "bootout", launchdDomain()+"/"+launchdLabel)
	} else if err = runTool(ctx, "systemctl", "--user", "disable", "--now", systemdUnit); err != nil {
		return err
	}
	if err = os.Remove(path); err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		if err = runTool(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
	}
	fmt.Println("Removed the background service; kept the login and archive.")
	return nil
}
