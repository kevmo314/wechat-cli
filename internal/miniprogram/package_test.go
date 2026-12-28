package miniprogram

import (
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestMiniProgramUnpackStaysInside(t *testing.T) {
	base := t.TempDir()
	if err := Unpack(map[string][]byte{"pages/a.js": []byte("x"), "b.js": nil}, filepath.Join(base, "good")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(base, "good", "pages", "a.js")); err != nil || string(data) != "x" {
		t.Fatalf("unexpected file: %q %v", data, err)
	}
	if err := Unpack(map[string][]byte{"../escaped": nil}, filepath.Join(base, "bad")); err == nil {
		t.Fatal("unpacked a file outside the output directory")
	}
	if _, err := os.Stat(filepath.Join(base, "escaped")); !os.IsNotExist(err) {
		t.Fatal("a file escaped the output directory")
	}
}

func TestMiniProgramPackageHosts(t *testing.T) {
	for address, want := range map[string]bool{
		"https://launchwxacode.wxqcloud.qq.com.cn/a": true, "https://res.servicewechat.qq.com/a": true,
		"http://a.qq.com/a": false, "https://qq.com.evil.test/a": false, "https://evilqq.com/a": false, "https://a.qq.com@evil.test/a": false,
	} {
		if u, err := url.Parse(address); err != nil || packageHost(u) != want {
			t.Errorf("%s: want %v (%v)", address, want, err)
		}
	}
}
