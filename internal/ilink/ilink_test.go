package ilink

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMessageProtocol(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer secret" || r.Header.Get("AuthorizationType") != "ilink_bot_token" {
			t.Errorf("incorrect auth or method")
		}
		uin, err := base64.StdEncoding.DecodeString(r.Header.Get("X-WECHAT-UIN"))
		if err != nil {
			t.Error(err)
		}
		if _, err := strconv.ParseUint(string(uin), 10, 32); err != nil {
			t.Error(err)
		}
		if r.Header.Get("iLink-App-ClientVersion") != "132106" || r.Header.Get("iLink-App-Id") != "bot" {
			t.Error("incorrect app metadata")
		}
		var body map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		var info map[string]string
		json.Unmarshal(body["base_info"], &info)
		if info["channel_version"] != ProtocolVersion || info["bot_agent"] != "WeChatCLI/0.1.0" {
			t.Error("incorrect base_info")
		}
		switch r.URL.Path {
		case "/ilink/bot/getupdates":
			if string(body["get_updates_buf"]) != `"cursor-1"` {
				t.Error("missing cursor")
			}
			fmt.Fprint(w, `{"ret":0,"get_updates_buf":"cursor-2","msgs":[{"message_id":9007199254740993,"from_user_id":"user","message_type":1,"context_token":"context","item_list":[{"type":1,"text_item":{"text":"你好"}}]}]}`)
		case "/ilink/bot/sendmessage":
			var msg map[string]any
			json.Unmarshal(body["msg"], &msg)
			if msg["to_user_id"] != "user" || msg["context_token"] != "context" || msg["message_type"] != float64(2) || msg["message_state"] != float64(2) || msg["client_id"] == "" {
				t.Error("incorrect outgoing envelope")
			}
			items := msg["item_list"].([]any)
			if items[0].(map[string]any)["text_item"].(map[string]any)["text"] != "hello" {
				t.Error("text lost")
			}
			fmt.Fprint(w, `{"ret":0}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.Path)
		}
	}))
	defer server.Close()
	client := New(server.URL, "secret")
	updates, err := client.Updates(context.Background(), "cursor-1")
	if err != nil {
		t.Fatal(err)
	}
	if updates.Cursor != "cursor-2" || !strings.Contains(string(updates.Messages[0]), "9007199254740993") {
		t.Fatal("cursor or integer precision lost")
	}
	var msg Message
	json.Unmarshal(updates.Messages[0], &msg)
	if msg.Text() != "你好" {
		t.Fatal("text mismatch")
	}
	if _, err := client.Send(context.Background(), msg.From, "hello", msg.Context); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatal(calls)
	}
}

func TestErrorsAndCancellation(t *testing.T) {
	for _, response := range []string{`{"ret":-14}`, `{"errcode":-14}`} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, response) }))
		_, err := New(server.URL, "secret").Updates(context.Background(), "")
		var apiErr *APIError
		if !errors.As(err, &apiErr) || apiErr.Code != -14 {
			t.Errorf("unexpected error %v", err)
		}
		server.Close()
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	_, err := New(server.URL, "").LoginStatus(ctx, "secret-qr", "")
	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "secret-qr") {
		t.Errorf("cancellation or redaction failed: %v", err)
	}
}

func TestTrustedBase(t *testing.T) {
	for _, u := range []string{"http://ilinkai.weixin.qq.com", "https://weixin.qq.com.evil.test", "https://evil.test", "https://user:pass@ilinkai.weixin.qq.com", "https://ilinkai.weixin.qq.com/path", "https://ilinkai.weixin.qq.com?token=x"} {
		if _, err := TrustedBase(u); err == nil {
			t.Errorf("accepted %s", u)
		}
	}
	if _, err := TrustedBase(DefaultBaseURL); err != nil {
		t.Fatal(err)
	}
}
