package cli

import (
	"context"
	"testing"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

func TestMiniProgramSearchPages(t *testing.T) {
	calls := 0
	next := func(page wechat.MiniProgramPage) (wechat.MiniProgramPage, error) {
		calls++
		// The second page repeats a result; the third adds nothing new.
		ids := [][]string{{"a", "b"}, {"b", "c"}, {"c"}}[min(calls, 3)-1]
		result := wechat.MiniProgramPage{Offset: page.Offset + 5, More: true}
		for _, id := range ids {
			result.Programs = append(result.Programs, wechat.MiniProgram{AppID: id})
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

func TestMiniProgramArguments(t *testing.T) {
	for _, args := range [][]string{{"nope"}, {"search"}, {"search", "--query", "x", "--limit", "0"}, {"info"}, {"fetch", "--app", "wx0123456789abcdef"}, {"fetch", "--app", "wx0123456789abcdef", "--output", t.TempDir()}} {
		if err := miniProgramCommand(context.Background(), nativeStore{t.TempDir()}, args); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
}

func TestParseMiniProgramLocation(t *testing.T) {
	if place, err := parseMiniProgramLocation("31.2, 121.4"); err != nil || place["latitude"] != 31.2 || place["longitude"] != 121.4 {
		t.Fatalf("%v, %v", place, err)
	}
	for _, value := range []string{"31.2", "x,1", "91,0", "0,181", "NaN,0"} {
		if _, err := parseMiniProgramLocation(value); err == nil {
			t.Errorf("accepted %q", value)
		}
	}
}
