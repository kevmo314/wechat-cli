package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

func TestDeviceSurvivesLogout(t *testing.T) {
	old, pending := bytes.Repeat([]byte{1}, 16), bytes.Repeat([]byte{2}, 16)
	for _, location := range []string{"", "profiles/desktop"} {
		for _, explicit := range []bool{false, true} {
			root := t.TempDir()
			base := Store{filepath.Join(root, "wechat-cli")}
			store := Store{filepath.Join(base.Dir, location)}
			// An unnamed profile is a desktop login from an earlier version.
			saveProfileFixture(t, store, "")
			s := nativeStore{filepath.Join(store.Dir, "native")}
			if err := s.save("login.json", wechat.LoginAttempt{Profile: wechat.AndroidTabletProfile, Device: pending}); err != nil {
				t.Fatal(err)
			}
			if err := nativeCommand(context.Background(), store, "logout", nil); err != nil {
				t.Fatal(err)
			}
			// Another profile now uses the old directory.
			saveProfileFixture(t, base, wechat.PhoneProfile)
			for profile, want := range map[string][]byte{wechat.DesktopProfile: old, wechat.AndroidTabletProfile: pending} {
				next, err := profileStore(base, root, profile, explicit)
				if err != nil || next == base {
					t.Fatalf("store: %v %v", next, err)
				}
				if got, err := savedDevice(next, profile); err != nil || !bytes.Equal(got, want) {
					t.Errorf("%q explicit=%v %s: %x %v", location, explicit, profile, got, err)
				}
			}
			if got, err := savedDevice(base, "other"); got != nil || err != nil {
				t.Errorf("shared a device: %x %v", got, err)
			}
		}
	}
}

func TestUnreadableDevice(t *testing.T) {
	for _, content := range []string{"{", "null", `"AQID"`} {
		store := Store{t.TempDir()}
		saveProfileFixture(t, store, wechat.DesktopProfile)
		if err := os.WriteFile(filepath.Join(store.Dir, deviceFile(wechat.DesktopProfile)), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := savedDevice(store, wechat.DesktopProfile); err == nil {
			t.Errorf("%s: silently replaced", content)
		}
		if err := nativeCommand(context.Background(), store, "logout", nil); err == nil {
			t.Errorf("%s: logout did not report it", content)
		}
		if _, err := os.Stat(filepath.Join(store.Dir, "native", "state.json")); !os.IsNotExist(err) {
			t.Errorf("%s: logout kept credentials: %v", content, err)
		}
	}
	if _, err := parseNativeLoginOptions([]string{"--resume", "--new-device"}); err == nil {
		t.Error("accepted --resume with --new-device")
	}
}
