package main

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kevmo314/wechat-cli/internal/localwechat"
	"github.com/kevmo314/wechat-cli/internal/native"
	_ "modernc.org/sqlite"
)

func buildMockLocalWeChat(t *testing.T, owner string) (accountDir, dbStorage string) {
	t.Helper()
	root := t.TempDir()
	accountDir = filepath.Join(root, owner+"_80f4")
	dbStorage = filepath.Join(accountDir, "db_storage")
	for _, sub := range []string{"contact", "session", "message"} {
		if err := os.MkdirAll(filepath.Join(dbStorage, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}

	execDB := func(rel, sqlStmt string) {
		db, err := sql.Open("sqlite", filepath.Join(dbStorage, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(sqlStmt); err != nil {
			db.Close()
			t.Fatal(err)
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
	}

	bob := "wxid_bob"
	bobSum := md5.Sum([]byte(bob))
	bobTable := "Msg_" + hex.EncodeToString(bobSum[:])

	execDB("contact/contact.db", `
		CREATE TABLE contact(username TEXT PRIMARY KEY, nick_name TEXT, remark TEXT, alias TEXT, flag INTEGER);
		INSERT INTO contact VALUES ('wxid_bob', 'Bob', 'Bobby', 'bob_id', 0);
	`)
	execDB("session/session.db", `
		CREATE TABLE SessionTable(username TEXT PRIMARY KEY, is_top INTEGER, unread_count INTEGER);
		INSERT INTO SessionTable VALUES ('wxid_bob', 1, 1);
	`)
	execDB("message/message_0.db", fmt.Sprintf(`
		CREATE TABLE Name2Id(user_name TEXT);
		INSERT INTO Name2Id(rowid, user_name) VALUES (1, 'wxid_bob'), (2, '%s');
		CREATE TABLE %s(
			local_id INTEGER PRIMARY KEY,
			server_id INTEGER,
			local_type INTEGER,
			create_time INTEGER,
			sort_seq INTEGER,
			real_sender_id INTEGER,
			status INTEGER,
			message_content TEXT,
			WCDB_CT_message_content INTEGER
		);
		INSERT INTO %s VALUES
			(1, 5001, 1, 1700000100, 1700000100001, 1, 3, 'hello from local wechat', 0),
			(2, 5002, 1, 1700000105, 1700000105001, 2, 2, 'reply from desktop', 0);
	`, owner, bobTable, bobTable))
	return accountDir, dbStorage
}

func captureStdout(t *testing.T, fn func() error) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	runErr := fn()
	w.Close()
	os.Stdout = orig
	data, readErr := io.ReadAll(r)
	r.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	return string(data), runErr
}

func TestLocalLinkCommandsAndReadOnlySafety(t *testing.T) {
	owner := "wxid_alice"
	accountDir, dbStorage := buildMockLocalWeChat(t, owner)
	cfgDir := filepath.Join(t.TempDir(), "wechat-cli")

	// 1. Detect local WeChat.
	out, err := captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "link-local", "--detect", "--data-dir", accountDir})
	})
	if err != nil {
		t.Fatalf("detect failed: %v", err)
	}
	var detected struct {
		Count int `json:"count"`
	}
	if err := json.Unmarshal([]byte(out), &detected); err != nil || detected.Count != 1 {
		t.Fatalf("unexpected detect output: %s (%v)", out, err)
	}

	// 2. Link local WeChat with --import into native archive.
	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "link-local", "--data-dir", accountDir, "--import", "--json"})
	})
	if err != nil {
		t.Fatalf("link-local --import failed: %v", err)
	}
	var linked map[string]any
	if err := json.Unmarshal([]byte(out), &linked); err != nil {
		t.Fatalf("invalid link json: %s", out)
	}
	if linked["linked"] != true || linked["read_only"] != true || linked["username"] != owner {
		t.Fatalf("unexpected link response: %v", linked)
	}
	if int(linked["imported_messages"].(float64)) != 2 || int(linked["imported_contacts"].(float64)) != 1 {
		t.Fatalf("unexpected import counts: %v", linked)
	}

	// Verify link.json permissions are 0600 inside a 0700 directory.
	linkPath := filepath.Join(cfgDir, "local", "link.json")
	info, err := os.Stat(linkPath)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("expected 0600 link.json, got %v %v", info, err)
	}

	// 3. Re-running import-local deduplicates existing messages (0 new messages).
	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "import-local", "--json"})
	})
	if err != nil {
		t.Fatalf("import-local failed: %v", err)
	}
	var reimport map[string]any
	if err := json.Unmarshal([]byte(out), &reimport); err != nil || int(reimport["imported_messages"].(float64)) != 0 {
		t.Fatalf("expected 0 duplicate imported messages, got %s", out)
	}

	// 4. Native snapshot sees imported contacts (including pinned flag) and messages.
	ns, err := openNativeStore(Store{cfgDir})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := ns.chatSnapshot(owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Messages) != 2 || !snap.Contacts["wxid_bob"].Pinned() || snap.Contacts["wxid_bob"].Remark != "Bobby" {
		t.Fatalf("unexpected imported native snapshot: %+v", snap)
	}

	// 5. --backend local status, contacts, history, and incremental read.
	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--backend", "local", "status"})
	})
	if err != nil || !strings.Contains(out, `"linked":true`) || !strings.Contains(out, `"read_only":true`) {
		t.Fatalf("unexpected local status: %s (%v)", out, err)
	}
	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--backend", "local", "contacts"})
	})
	if err != nil || strings.TrimSpace(out) != "wxid_bob" {
		t.Fatalf("unexpected local contacts: %q (%v)", out, err)
	}
	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--backend", "local", "history", "--limit", "10"})
	})
	if err != nil || !strings.Contains(out, "hello from local wechat") || !strings.Contains(out, "reply from desktop") {
		t.Fatalf("unexpected local history: %s (%v)", out, err)
	}
	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--backend", "local", "read", "--json"})
	})
	if err != nil || len(strings.Split(strings.TrimSpace(out), "\n")) != 2 {
		t.Fatalf("expected 2 messages on first local read, got %q (%v)", out, err)
	}
	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--backend", "local", "read", "--json"})
	})
	if err != nil || strings.TrimSpace(out) != "" {
		t.Fatalf("expected 0 messages on second local read, got %q (%v)", out, err)
	}

	// 6. --backend local send must fail cleanly explaining read-only coexistence.
	if err := run(context.Background(), []string{"--config-dir", cfgDir, "--backend", "local", "send", "--to", "wxid_bob", "--text", "hi"}); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatalf("expected read-only error for local send, got %v", err)
	}

	// 7. unlink-local removes link.json without touching dbStorage.
	if _, err := captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "unlink-local"})
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(linkPath); !os.IsNotExist(err) {
		t.Fatalf("expected link.json removed, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(dbStorage, "contact", "contact.db")); err != nil {
		t.Fatalf("unlink-local must never modify local WeChat db_storage: %v", err)
	}
}

func TestImportLocalRejectsAccountMismatch(t *testing.T) {
	accountDir, _ := buildMockLocalWeChat(t, "wxid_alice")
	cfgDir := filepath.Join(t.TempDir(), "wechat-cli")
	ns, err := openNativeStore(Store{cfgDir})
	if err != nil {
		t.Fatal(err)
	}
	other := &native.Account{
		Profile:     native.AndroidTabletProfile,
		Host:        "long.weixin.qq.com",
		Username:    "wxid_other",
		UIN:         99,
		Device:      bytes.Repeat([]byte{1}, 16),
		RequestKey:  bytes.Repeat([]byte{2}, 24),
		ResponseKey: bytes.Repeat([]byte{3}, 24),
	}
	if err := ns.save("state.json", nativeState{Account: other}); err != nil {
		t.Fatal(err)
	}
	err = run(context.Background(), []string{"--config-dir", cfgDir, "import-local", "--data-dir", accountDir})
	if err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("expected account mismatch error, got %v", err)
	}
}

func TestLocalChatServiceAndReadOnlyTUI(t *testing.T) {
	owner := "wxid_alice"
	_, dbStorage := buildMockLocalWeChat(t, owner)
	ls, err := openLocalStore(Store{t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := localwechat.ReadSnapshot(context.Background(), owner, dbStorage, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	fp, err := localwechat.ComputeFingerprint(dbStorage)
	if err != nil {
		t.Fatal(err)
	}
	svc := &localChatService{
		store:        ls,
		owner:        owner,
		dbStorageDir: dbStorage,
		cursor:       snap.Cursor,
		lastFP:       fp,
	}
	// Unchanged DB returns empty sync result cleanly.
	res := svc.sync(context.Background())
	if res.Err != nil || len(res.Messages) != 0 {
		t.Fatalf("expected empty sync on unchanged DB, got %+v", res)
	}

	// Read-only TUI renders Local Desktop label and blocks sending without wiping draft.
	m := newChatModel(context.Background(), svc, owner, localProfileName, chatSnapshot{
		Messages: snap.Messages,
		Contacts: snap.Contacts,
	}, false)
	m.readOnly = true
	m.resize(100, 30)
	m.composer.SetValue("draft text")
	if cmd := m.submit(); cmd != nil {
		t.Fatal("read-only submit should not issue a send command")
	}
	if m.composer.Value() != "draft text" {
		t.Fatal("read-only submit cleared composer draft")
	}
	view := m.View()
	if !strings.Contains(view, "Local Desktop") || !strings.Contains(view, "LOCAL DESKTOP") {
		t.Fatalf("expected Local Desktop indicator in TUI view, got:\n%s", view)
	}
}

func TestProfileLocalAutoDiscoverWithoutExplicitLink(t *testing.T) {
	owner := "wxid_alice"
	accountDir, _ := buildMockLocalWeChat(t, owner)
	cfgDir := filepath.Join(t.TempDir(), "wechat-cli")
	t.Setenv("WECHAT_LOCAL_DATA_DIR", accountDir)

	// status, contacts, history, and read all work directly via --profile local with no link-local step.
	out, err := captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--profile", "local", "status"})
	})
	if err != nil || !strings.Contains(out, `"auto_detected":true`) || !strings.Contains(out, `"username":"wxid_alice"`) {
		t.Fatalf("expected auto-detected local status, got %q (%v)", out, err)
	}

	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--profile", "local", "contacts"})
	})
	if err != nil || strings.TrimSpace(out) != "wxid_bob" {
		t.Fatalf("expected auto-detected local contacts, got %q (%v)", out, err)
	}

	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--profile", "local", "history", "--limit", "5"})
	})
	if err != nil || !strings.Contains(out, "hello from local wechat") {
		t.Fatalf("expected auto-detected local history, got %q (%v)", out, err)
	}

	out, err = captureStdout(t, func() error {
		return run(context.Background(), []string{"--config-dir", cfgDir, "--profile", "local", "read", "--json"})
	})
	if err != nil || len(strings.Split(strings.TrimSpace(out), "\n")) != 2 {
		t.Fatalf("expected 2 messages on first auto-detected local read, got %q (%v)", out, err)
	}
}
