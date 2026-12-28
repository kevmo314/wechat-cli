package miniprogram

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/gofrs/flock"

	"github.com/kevmo314/wechat-cli/internal/atomicfile"
	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

// Jar is the path of one JSON file with a section for each AppID, as
// a cookie jar has for each domain. It holds what programs save on a phone,
// including their own sign-ins, but never the WeChat session.
type Jar string

// OpenJar checks an existing jar, or prepares the folder for a new one.
func OpenJar(path string) (Jar, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	// Write through a link, so that saving does not replace it.
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	jar := Jar(path)
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return jar, err
	}
	_, err = jar.read()
	return jar, err
}

func (j Jar) read() (map[string]map[string]json.RawMessage, error) {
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
		if !wechat.IsMiniProgramAppID(app) {
			return nil, fmt.Errorf("%s is not a mini program jar", j)
		}
	}
	return programs, nil
}

// set saves one value, or removes it when value is empty or null. It rereads
// the file under a lock, so programs running at once keep each other's data.
func (j Jar) set(app, key string, value json.RawMessage) error {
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
	if size > maxStorage {
		return errors.New("mini program storage is full")
	}
	data, err := json.Marshal(programs)
	if err != nil {
		return err
	}
	return atomicfile.Write(string(j), data)
}
