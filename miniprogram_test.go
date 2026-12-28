package main

import (
	"context"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/kevmo314/wechat-cli/internal/native"
)

func TestMiniProgramSearchPages(t *testing.T) {
	calls := 0
	next := func(page native.MiniProgramPage) (native.MiniProgramPage, error) {
		calls++
		// The second page repeats a result; the third adds nothing new.
		ids := [][]string{{"a", "b"}, {"b", "c"}, {"c"}}[min(calls, 3)-1]
		result := native.MiniProgramPage{Offset: page.Offset + 5, More: true}
		for _, id := range ids {
			result.Programs = append(result.Programs, native.MiniProgram{AppID: id})
		}
		return result, nil
	}
	if got, err := searchMiniPrograms(10, next); err != nil || len(got) != 3 || calls != 3 {
		t.Fatalf("got %d results in %d calls: %v", len(got), calls, err)
	}
	calls = 0
	if got, _ := searchMiniPrograms(2, next); len(got) != 2 || calls != 1 {
		t.Fatalf("limit ignored: %d results in %d calls", len(got), calls)
	}
}

func TestMiniProgramUnpackStaysInside(t *testing.T) {
	base := t.TempDir()
	if err := unpackMiniProgram(map[string][]byte{"pages/a.js": []byte("x"), "b.js": nil}, filepath.Join(base, "good")); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(filepath.Join(base, "good", "pages", "a.js")); err != nil || string(data) != "x" {
		t.Fatalf("unexpected file: %q %v", data, err)
	}
	if err := unpackMiniProgram(map[string][]byte{"../escaped": nil}, filepath.Join(base, "bad")); err == nil {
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
		if u, err := url.Parse(address); err != nil || miniProgramPackageHost(u) != want {
			t.Errorf("%s: want %v (%v)", address, want, err)
		}
	}
}

func TestMiniProgramArguments(t *testing.T) {
	for _, args := range [][]string{{"nope"}, {"search"}, {"search", "--query", "x", "--limit", "0"}, {"info"}, {"fetch", "--app", "wx0123456789abcdef"}, {"fetch", "--app", "wx0123456789abcdef", "--output", t.TempDir()}} {
		if err := miniProgramCommand(context.Background(), nativeStore{t.TempDir()}, args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}
