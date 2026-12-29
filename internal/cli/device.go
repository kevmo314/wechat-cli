package cli

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

// deviceStore is the top of the configuration directory. A profile can be
// saved there or under profiles, and logging out can change which is used.
func deviceStore(store Store) nativeStore {
	parent := filepath.Dir(store.Dir)
	switch filepath.Base(store.Dir) {
	case "phone", "tablet", "desktop":
		if filepath.Base(parent) == "profiles" {
			return nativeStore{filepath.Dir(parent)}
		}
	}
	return nativeStore{store.Dir}
}

func deviceFile(profile string) string { return "device-" + profile + ".json" }

// savedDevice returns the ID a profile last logged in with, or nil.
func savedDevice(store Store, profile string) (device []byte, err error) {
	err = deviceStore(store).load(deviceFile(profile), &device)
	if err == nil && len(device) != 16 {
		err = errors.New("invalid saved device ID")
	}
	if !errors.Is(err, os.ErrNotExist) {
		return device, err
	}
	// Older versions kept the ID only in the login or the pending attempt.
	s := nativeStore{filepath.Join(store.Dir, "native")}
	var state nativeState
	if s.load("state.json", &state) == nil && state.Account != nil {
		if name, _ := wechat.NormalizeProfile(state.Account.Profile); name == profile {
			return state.Account.Device, nil
		}
	}
	var attempt wechat.LoginAttempt
	if s.load("login.json", &attempt) == nil {
		if name, _ := wechat.NormalizeProfile(attempt.Profile); name == profile {
			return attempt.Device, nil
		}
	}
	return nil, nil
}

// keepDevices saves the IDs held only by files that logout removes.
func keepDevices(store Store) error {
	var errs []error
	for _, profile := range []string{wechat.DesktopProfile, wechat.AndroidTabletProfile, wechat.PhoneProfile} {
		device, err := savedDevice(store, profile)
		if err == nil && device != nil {
			err = deviceStore(store).save(deviceFile(profile), device)
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
