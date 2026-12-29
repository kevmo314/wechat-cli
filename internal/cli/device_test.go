package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

func deviceAccount(profile string, device []byte) nativeState {
	return nativeState{Account: &wechat.Account{Host: wechat.DefaultHost, Profile: profile, Device: device, UIN: 1, Username: "wxid_a",
		RequestKey: make([]byte, 24), ResponseKey: make([]byte, 24)}}
}

func TestDeviceSurvivesLogout(t *testing.T) {
	old, pending := bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)
	for _, location := range []string{"", "profiles/desktop"} {
		for _, explicit := range []bool{false, true} {
			root := t.TempDir()
			base := Store{filepath.Join(root, "wechat-cli")}
			s, err := openNativeStore(Store{filepath.Join(base.Dir, location)})
			if err != nil {
				t.Fatal(err)
			}
			// An unnamed profile is a desktop login from an earlier version.
			if err = s.save("state.json", deviceAccount("", old)); err != nil {
				t.Fatal(err)
			}
			if err = s.save("login.json", wechat.LoginAttempt{Profile: wechat.AndroidTabletProfile, Device: pending}); err != nil {
				t.Fatal(err)
			}
			if err = nativeCommand(context.Background(), Store{filepath.Join(base.Dir, location)}, "logout", nil); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Stat(filepath.Join(s.dir, "state.json")); !os.IsNotExist(err) {
				t.Fatalf("login remains: %v", err)
			}
			store, err := profileStore(base, root, wechat.DesktopProfile, explicit)
			if err != nil {
				t.Fatal(err)
			}
			next := nativeStore{filepath.Join(store.Dir, "native")}
			if got, err := next.loginDevice(wechat.DesktopProfile, false); err != nil || !bytes.Equal(got, old) {
				t.Errorf("%q explicit=%v: desktop %x %v", location, explicit, got, err)
			}
			if got, _ := next.loginDevice(wechat.AndroidTabletProfile, false); !bytes.Equal(got, pending) {
				t.Errorf("tablet: %x", got)
			}
			if got, _ := next.loginDevice(wechat.PhoneProfile, false); got != nil {
				t.Errorf("phone shares a device: %x", got)
			}
		}
	}
}

func TestReplaceDevice(t *testing.T) {
	s := nativeStore{t.TempDir()}
	old, replacement := bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)
	if err := s.save("state.json", deviceAccount(wechat.DesktopProfile, old)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.loginDevice(wechat.DesktopProfile, true); got != nil || err != nil {
		t.Errorf("reset kept %x %v", got, err)
	}
	if err := s.saveDevice(wechat.DesktopProfile, replacement); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.loginDevice(wechat.DesktopProfile, false); !bytes.Equal(got, replacement) {
		t.Errorf("saved login overrode the new device: %x", got)
	}
	if err := os.WriteFile(filepath.Join(s.dir, deviceFile), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.loginDevice(wechat.DesktopProfile, false); err == nil {
		t.Error("silently replaced an unreadable device")
	}
	if err := s.saveDevice(wechat.DesktopProfile, replacement); err != nil {
		t.Fatal(err)
	}
	if got, err := s.loginDevice(wechat.DesktopProfile, false); err != nil || !bytes.Equal(got, replacement) {
		t.Errorf("after reset: %x %v", got, err)
	}
	if _, err := parseNativeLoginOptions([]string{"--resume", "--new-device"}); err == nil {
		t.Error("accepted --resume with --new-device")
	}
}
