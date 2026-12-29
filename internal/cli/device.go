package cli

import (
	"errors"
	"fmt"
	"os"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

// deviceFile holds the device ID of each profile. It is separate from the
// login so that logging in again does not look like a new device.
const deviceFile = "device.json"

func (s nativeStore) devices() (map[string][]byte, error) {
	devices := map[string][]byte{}
	if err := s.load(deviceFile, &devices); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if devices == nil {
		devices = map[string][]byte{}
	}
	// Older versions kept the ID only in the login or the pending attempt.
	var state nativeState
	if s.load("state.json", &state) == nil && state.Account != nil {
		addDevice(devices, state.Account.Profile, state.Account.Device)
	}
	var attempt wechat.LoginAttempt
	if s.load("login.json", &attempt) == nil {
		addDevice(devices, attempt.Profile, attempt.Device)
	}
	return devices, nil
}

func addDevice(devices map[string][]byte, profile string, device []byte) {
	profile, err := wechat.NormalizeProfile(profile)
	if err == nil && len(device) == wechat.DeviceIDSize && devices[profile] == nil {
		devices[profile] = device
	}
}

// loginDevice returns the ID to log in with, or nil to create one.
func (s nativeStore) loginDevice(profile string, reset bool) ([]byte, error) {
	if reset {
		return nil, nil
	}
	devices, err := s.devices()
	if err != nil {
		return nil, fmt.Errorf("%w; use login --new-device to replace it", err)
	}
	return devices[profile], nil
}

func (s nativeStore) saveDevice(profile string, device []byte) error {
	profile, err := wechat.NormalizeProfile(profile)
	if err != nil {
		return err
	}
	devices, err := s.devices()
	if err != nil {
		// Only login --new-device gets here with an unreadable file.
		devices = map[string][]byte{}
	}
	devices[profile] = device
	return s.save(deviceFile, devices)
}

// keepDevices saves the IDs held by files that logout removes.
func (s nativeStore) keepDevices() error {
	devices, err := s.devices()
	if err != nil || len(devices) == 0 {
		return err
	}
	return s.save(deviceFile, devices)
}

func (s nativeStore) hasDevice(profile string) bool {
	devices, err := s.devices()
	return err == nil && devices[profile] != nil
}
