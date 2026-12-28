package miniprogram

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

const maxPackage = 64 * 1024 * 1024

// Load keeps packages by checksum, so each is fetched once.
func Load(ctx context.Context, cache, address, checksum string) (map[string][]byte, error) {
	if raw, err := hex.DecodeString(checksum); err != nil || len(raw) != md5.Size {
		return nil, errors.New("WeChat returned an unexpected package checksum")
	}
	name := filepath.Join(cache, strings.ToLower(checksum)+".wxapkg")
	data, err := os.ReadFile(name)
	if sum := md5.Sum(data); err != nil || hex.EncodeToString(sum[:]) != strings.ToLower(checksum) {
		if data, err = Download(ctx, address, strings.ToLower(checksum)); err != nil {
			return nil, err
		}
		if err = os.MkdirAll(cache, 0700); err != nil {
			return nil, err
		}
		if err = os.WriteFile(name, data, 0600); err != nil {
			return nil, err
		}
	}
	return wechat.ReadMiniProgramPackage(data)
}

func packageHost(address *url.URL) bool {
	host := address.Hostname()
	return address.Scheme == "https" && address.User == nil && (host == "res.servicewechat.com" || strings.HasSuffix(host, ".qq.com") || strings.HasSuffix(host, ".qq.com.cn"))
}

// Download fetches a package and checks it against its published checksum.
func Download(ctx context.Context, address, checksum string) ([]byte, error) {
	target, err := url.Parse(address)
	if err != nil || !packageHost(target) {
		return nil, errors.New("WeChat returned an unexpected package address")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 3 || !packageHost(r.URL) {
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
	data, err := io.ReadAll(io.LimitReader(response.Body, maxPackage+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPackage {
		return nil, errors.New("package is too large")
	}
	if sum := md5.Sum(data); !strings.EqualFold(hex.EncodeToString(sum[:]), checksum) {
		return nil, errors.New("package does not match its published checksum")
	}
	return data, nil
}

// Unpack writes a package into a new directory. It never runs it.
func Unpack(files map[string][]byte, output string) error {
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
