package cli

import (
	"crypto/md5"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klauspost/compress/zstd"
)

func desktopFixture(t *testing.T, root, name, query string, args ...any) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func TestDesktopImport(t *testing.T) {
	root, config := t.TempDir(), t.TempDir()
	desktopFixture(t, root, "contact/contact.db", `CREATE TABLE contact(username,nick_name,remark,alias);
 INSERT INTO contact VALUES('alice','Alice','Friend',NULL)`)
	desktopFixture(t, root, "session/session.db", `CREATE TABLE SessionTable(username);
 INSERT INTO SessionTable VALUES('room@chatroom')`)
	enc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer enc.Close()
	for i, peer := range []string{"alice", "room@chatroom"} {
		table := fmt.Sprintf("Msg_%x", md5.Sum([]byte(peer)))
		desktopFixture(t, root, fmt.Sprintf("message/message_%d.db", i), fmt.Sprintf(`
 CREATE TABLE Name2Id(user_name);
 INSERT INTO Name2Id VALUES('%s');
 CREATE TABLE %[2]s(local_id,server_id,local_type,create_time,real_sender_id,message_content,compress_content,sort_seq);
 INSERT INTO %[2]s VALUES(1,?, ?,?,1,?,?,1)`, []string{"me", "bob"}[i], table),
			[]int64{9007199254740993, 0}[i], []int64{49 + (5 << 32), 1}[i], 100+i, []string{"sent", ""}[i], [][]byte{nil, enc.EncodeAll([]byte("bob:\n你好"), nil)}[i])
	}
	args := []string{"--config-dir", config, "import", "--self", "me", root}
	for range 2 {
		if err := run(t.Context(), args); err != nil {
			t.Fatal(err)
		}
	}
	s, err := openNativeStore(Store{config})
	if err != nil {
		t.Fatal(err)
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, "batches", "*.json"))
	if len(files) != 1 {
		t.Fatalf("expected one batch, got %v", files)
	}
	snap, err := s.chatSnapshot("me")
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Messages) != 2 || snap.Contacts["alice"].Remark != "Friend" {
		t.Fatalf("%+v", snap)
	}
	a, b := snap.Messages[0], snap.Messages[1]
	if a.ID != "9007199254740993" || a.Type != 49 || !a.Outgoing || a.To != "alice" || a.Text != "sent" {
		t.Fatalf("%+v", a)
	}
	if b.Sender != "bob" || b.Peer != "room@chatroom" || b.Text != "你好" || b.Outgoing || b.To != "me" {
		t.Fatalf("%+v", b)
	}
	if other, err := s.history("other"); err != nil || len(other) != 0 {
		t.Fatalf("%v %v", other, err)
	}
}

func TestDesktopImportInvalidShardIsAtomic(t *testing.T) {
	root, config := t.TempDir(), t.TempDir()
	desktopFixture(t, root, "message/message_0.db", `CREATE TABLE Name2Id(user_name);
 INSERT INTO Name2Id VALUES('alice');
 CREATE TABLE Msg_6384e2b2184bcbf58eccf10ca7a6563c(local_id,server_id,local_type,create_time,real_sender_id,message_content,compress_content,sort_seq);
 INSERT INTO Msg_6384e2b2184bcbf58eccf10ca7a6563c VALUES(1,123,1,100,1,'ok',NULL,1)`)
	if err := os.WriteFile(filepath.Join(root, "message/message_1.db"), []byte("not SQLite"), 0600); err != nil {
		t.Fatal(err)
	}
	err := run(t.Context(), []string{"--config-dir", config, "import", "--self", "me", root})
	if err == nil || !strings.Contains(err.Error(), "message_1.db") {
		t.Fatalf("unexpected error %v", err)
	}
	if _, err := os.Stat(filepath.Join(config, "native", "batches")); !os.IsNotExist(err) {
		t.Fatal("unexpected journal")
	}
}
