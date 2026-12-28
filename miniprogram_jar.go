package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"
	"github.com/kevmo314/wechat-cli/internal/native"
)

// miniProgramJar is one JSON file with a section for each AppID, as a cookie
// jar has for each domain. It holds what programs save on a phone, including
// their own sign-ins, but never the WeChat session.
type miniProgramJar struct{ path string }

func openMiniProgramJar(path string) (miniProgramJar, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return miniProgramJar{}, err
	}
	// Write through a link, so that saving does not replace it.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	jar := miniProgramJar{path}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return jar, err
	}
	_, err = jar.read()
	return jar, err
}

func (j miniProgramJar) read() (map[string]map[string]json.RawMessage, error) {
	programs := map[string]map[string]json.RawMessage{}
	data, err := os.ReadFile(j.path)
	if errors.Is(err, os.ErrNotExist) {
		return programs, nil
	}
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, &programs); err != nil {
		return nil, fmt.Errorf("%s is not a mini program jar", j.path)
	}
	for app := range programs {
		if !native.IsMiniProgramAppID(app) {
			return nil, fmt.Errorf("%s is not a mini program jar", j.path)
		}
	}
	return programs, nil
}

// set saves one value, or removes it when value is empty or null. It rereads
// the file under a lock, so programs running at once keep each other's data.
func (j miniProgramJar) set(app, key string, value json.RawMessage) error {
	lock := flock.New(j.path + ".lock")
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
	return nativeStore{filepath.Dir(j.path)}.save(filepath.Base(j.path), programs)
}
