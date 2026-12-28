package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"

	"github.com/kevmo314/wechat-cli/internal/ilink"
)

func TestLoginRefreshAndVerification(t *testing.T) {
	qrCount, polls, shown, verified := 0, 0, 0, 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("credentials leaked to login")
		}
		switch r.URL.Path {
		case "/ilink/bot/get_bot_qrcode":
			qrCount++
			if r.Method != "POST" || r.URL.Query().Get("bot_type") != "3" {
				t.Error("incorrect QR request")
			}
			var body map[string]json.RawMessage
			json.NewDecoder(r.Body).Decode(&body)
			if body["base_info"] != nil || string(body["local_token_list"]) != `[]` {
				t.Error("incorrect QR body")
			}
			fmt.Fprintf(w, `{"qrcode":"qr%d","qrcode_img_content":"https://example.com/pair"}`, qrCount)
		case "/ilink/bot/get_qrcode_status":
			polls++
			if r.Method != "GET" || r.Header.Get("AuthorizationType") != "" || r.Header.Get("X-WECHAT-UIN") != "" {
				t.Error("incorrect QR status headers")
			}
			switch polls {
			case 1:
				fmt.Fprint(w, `{"status":"expired"}`)
			case 2:
				if r.URL.Query().Get("qrcode") != "qr2" {
					t.Error("QR not refreshed")
				}
				fmt.Fprint(w, `{"status":"need_verifycode"}`)
			case 3:
				if r.URL.Query().Get("verify_code") != "123456" {
					t.Error("verification missing")
				}
				fmt.Fprint(w, `{"status":"confirmed","bot_token":"secret","ilink_bot_id":"bot","baseurl":"https://ilinkai.weixin.qq.com"}`)
			default:
				t.Error("extra poll")
			}
		}
	}))
	defer server.Close()
	status, err := performLogin(context.Background(), ilink.New(server.URL, ""), []string{}, func(q ilink.QRCode) error { shown++; return nil }, func(context.Context) (string, error) { verified++; return "123456", nil })
	if err != nil {
		t.Fatal(err)
	}
	if status.Token != "secret" || shown != 2 || verified != 1 {
		t.Fatal("login flow incomplete")
	}
}

func TestStoreConcurrentUpdatesAndReaderLock(t *testing.T) {
	store := Store{filepath.Join(t.TempDir(), "private")}
	if err := store.update(func(s *State) error { s.Token = "secret"; return nil }); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := store.update(func(s *State) error { s.Contexts[strconv.Itoa(i)] = "context"; return nil }); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	state, err := store.load()
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Contexts) != 20 || state.Token != "secret" {
		t.Fatal("lost concurrent updates")
	}
	stat, err := os.Stat(filepath.Join(store.Dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if stat.Mode().Perm() != 0600 {
		t.Fatalf("credentials permissions: %o", stat.Mode().Perm())
	}
	lock, err := store.readerLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if second, err := store.readerLock(); err == nil {
		second.Close()
		t.Fatal("multiple readers allowed")
	}
}
