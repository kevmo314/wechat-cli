package localwechat

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/sha512"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/kevmo314/wechat-cli/internal/native"
	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

// encryptSQLiteSQLCipher4 encrypts a plaintext 4096-page SQLite file using SQLCipher 4
// (AES-256-CBC + HMAC-SHA512 + PBKDF2-HMAC-SHA512 256,000 rounds) and returns the encrypted
// bytes plus the 16-byte salt and derived 32-byte encKey.
func encryptSQLiteSQLCipher4(t *testing.T, plain []byte, passphrase []byte) (encrypted, salt, encKey []byte) {
	t.Helper()
	if len(plain)%sqlcipherPageSize != 0 {
		t.Fatalf("plaintext SQLite size %d not a multiple of 4096", len(plain))
	}
	salt = make([]byte, sqlcipherSaltSize)
	if _, err := rand.Read(salt); err != nil {
		t.Fatal(err)
	}
	var err error
	encKey, err = deriveSQLCipherKey(passphrase, salt)
	if err != nil {
		t.Fatal(err)
	}
	hmacKey, err := deriveSQLCipherHMACKey(encKey, salt)
	if err != nil {
		t.Fatal(err)
	}
	pages := uint32(len(plain) / sqlcipherPageSize)
	encrypted = make([]byte, len(plain))
	for p := uint32(1); p <= pages; p++ {
		off := int(p-1) * sqlcipherPageSize
		encPage := encryptSQLCipherPage(t, plain[off:off+sqlcipherPageSize], p, salt, encKey, hmacKey)
		copy(encrypted[off:off+sqlcipherPageSize], encPage)
	}
	return encrypted, salt, encKey
}

func encryptSQLCipherPage(t *testing.T, plainPage []byte, pageNum uint32, salt, encKey, hmacKey []byte) []byte {
	t.Helper()
	if len(plainPage) != sqlcipherPageSize {
		t.Fatalf("unexpected page size %d", len(plainPage))
	}
	ivStart := sqlcipherPageSize - sqlcipherReserveSize
	macStart := sqlcipherPageSize - sqlcipherHMACSize
	offset := 0
	if pageNum == 1 {
		offset = sqlcipherSaltSize
	}
	iv := make([]byte, sqlcipherIVSize)
	if _, err := rand.Read(iv); err != nil {
		t.Fatal(err)
	}
	block, err := aes.NewCipher(encKey)
	if err != nil {
		t.Fatal(err)
	}
	ciphertext := make([]byte, ivStart-offset)
	cipher.NewCBCEncrypter(block, iv).CryptBlocks(ciphertext, plainPage[offset:ivStart])

	out := make([]byte, sqlcipherPageSize)
	if pageNum == 1 {
		copy(out[:sqlcipherSaltSize], salt)
	}
	copy(out[offset:ivStart], ciphertext)
	copy(out[ivStart:macStart], iv)

	mac := hmac.New(sha512.New, hmacKey)
	mac.Write(out[offset:macStart])
	var pgLE [4]byte
	binary.LittleEndian.PutUint32(pgLE[:], pageNum)
	mac.Write(pgLE[:])
	copy(out[macStart:], mac.Sum(nil))
	return out
}

func buildTestWAL(t *testing.T, frames []struct {
	pageNum    uint32
	commitSize uint32
	data       []byte
}, trailingUncommitted *struct {
	pageNum uint32
	data    []byte
}) []byte {
	t.Helper()
	hdr := make([]byte, walHeaderSize)
	binary.BigEndian.PutUint32(hdr[0:4], walMagicLE)
	binary.BigEndian.PutUint32(hdr[4:8], walFormat)
	binary.BigEndian.PutUint32(hdr[8:12], sqlcipherPageSize)
	binary.BigEndian.PutUint32(hdr[12:16], 1)
	copy(hdr[16:20], []byte{0x11, 0x22, 0x33, 0x44})
	copy(hdr[20:24], []byte{0x55, 0x66, 0x77, 0x88})
	s0, s1 := walChecksum(hdr[0:24], 0, 0, false)
	binary.BigEndian.PutUint32(hdr[24:28], s0)
	binary.BigEndian.PutUint32(hdr[28:32], s1)

	var out bytes.Buffer
	out.Write(hdr)
	appendFrame := func(pageNum, commitSize uint32, data []byte) {
		fh := make([]byte, walFrameHdr)
		binary.BigEndian.PutUint32(fh[0:4], pageNum)
		binary.BigEndian.PutUint32(fh[4:8], commitSize)
		copy(fh[8:12], hdr[16:20])
		copy(fh[12:16], hdr[20:24])
		s0, s1 = walChecksum(fh[0:8], s0, s1, false)
		s0, s1 = walChecksum(data, s0, s1, false)
		binary.BigEndian.PutUint32(fh[16:20], s0)
		binary.BigEndian.PutUint32(fh[20:24], s1)
		out.Write(fh)
		out.Write(data)
	}
	for _, f := range frames {
		appendFrame(f.pageNum, f.commitSize, f.data)
	}
	if trailingUncommitted != nil {
		appendFrame(trailingUncommitted.pageNum, 0, trailingUncommitted.data)
	}
	return out.Bytes()
}

// makeSQLiteBytes creates a 4096-byte-page SQLite DB with 80 reserve bytes per page
// (matching real SQLCipher 4 layout where byte 20 of the header is 0x50 and SQLite
// never places B-tree cells in the last 80 bytes of any page).
func makeSQLiteBytes(t *testing.T, initSQL func(*sql.DB)) []byte {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.db")
	// 1. Initialize an empty 1-page 4096-byte SQLite database.
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("PRAGMA page_size = 4096; PRAGMA journal_mode = DELETE; CREATE TABLE _seed(x); DROP TABLE _seed; VACUUM;"); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	// 2. Set reserved space per page (header byte 20) to 80 bytes (0x50), matching SQLCipher 4,
	// and update page 1's empty B-tree cell content start offset (bytes 105..107) to usableSize (4016).
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	raw[20] = sqlcipherReserveSize
	binary.BigEndian.PutUint16(raw[105:107], sqlcipherPageSize-sqlcipherReserveSize)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	// 3. Reopen and populate tables; SQLite honors header byte 20 and preserves the 80-byte reserve.
	db, err = sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	initSQL(db)
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func makeProtoRoomExt(members [][2]string) []byte {
	var out []byte
	appendBytes := func(buf []byte, field uint64, val []byte) []byte {
		buf = binary.AppendUvarint(buf, (field<<3)|2)
		buf = binary.AppendUvarint(buf, uint64(len(val)))
		return append(buf, val...)
	}
	for _, m := range members {
		var entry []byte
		entry = appendBytes(entry, 1, []byte(m[0]))
		entry = appendBytes(entry, 2, []byte(m[1]))
		out = appendBytes(out, 1, entry)
	}
	return out
}

func TestDiscoverAppdataPointerAndMetadata(t *testing.T) {
	home := t.TempDir()
	xwechat := filepath.Join(home, ".xwechat")
	if err := os.MkdirAll(filepath.Join(xwechat, "config"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(xwechat, "login", "wxid_alice"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xwechat, "config", "51a1fffea11325a1e4104c6b3de47af7.ini"), []byte("Appdata:Downloads"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(xwechat, "login", "wxid_alice", "key_info.dat"), make([]byte, 180), 0600); err != nil {
		t.Fatal(err)
	}

	filesRoot := filepath.Join(home, "Downloads", "xwechat_files")
	accountDir := filepath.Join(filesRoot, "wxid_alice_80f4")
	dbStorage := filepath.Join(accountDir, "db_storage")
	for _, sub := range []string{"contact", "session", "message"} {
		if err := os.MkdirAll(filepath.Join(dbStorage, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Create key_info.db
	keyInfoDir := filepath.Join(filesRoot, "all_users", "login", "wxid_alice")
	if err := os.MkdirAll(keyInfoDir, 0700); err != nil {
		t.Fatal(err)
	}
	keyInfoPath := filepath.Join(keyInfoDir, "key_info.db")
	kdb, err := sql.Open("sqlite", keyInfoPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kdb.Exec(`CREATE TABLE LoginKeyInfoTable(user_name_md5 TEXT, key_md5 TEXT, key_info_md5 TEXT, key_info_data BLOB);
		INSERT INTO LoginKeyInfoTable VALUES ('a', 'b', 'c', X'0102');`); err != nil {
		t.Fatal(err)
	}
	kdb.Close()

	// Write a fake encrypted contact.db and an active WAL file.
	fakeEnc := make([]byte, sqlcipherPageSize)
	copy(fakeEnc[:16], []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	if err := os.WriteFile(filepath.Join(dbStorage, "contact", "contact.db"), fakeEnc, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dbStorage, "contact", "contact.db-wal"), make([]byte, 64), 0600); err != nil {
		t.Fatal(err)
	}

	found, err := Discover(DiscoverOptions{HomeDir: home})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 {
		t.Fatalf("expected 1 installation, got %d", len(found))
	}
	inst := found[0]
	if inst.Username != "wxid_alice" {
		t.Fatalf("expected wxid_alice, got %q", inst.Username)
	}
	if inst.DBStorageDir != dbStorage {
		t.Fatalf("expected db_storage %s, got %s", dbStorage, inst.DBStorageDir)
	}
	if !inst.ActiveWAL || inst.KeyInfoRows != 1 || inst.KeyInfoDat == "" {
		t.Fatalf("unexpected installation metadata: %+v", inst)
	}
	if len(inst.Databases) != 1 || !inst.Databases[0].Encrypted || inst.Databases[0].Salt != "0102030405060708090a0b0c0d0e0f10" {
		t.Fatalf("unexpected database inventory: %+v", inst.Databases)
	}
}

func TestSQLCipher4EncryptDecryptWALAndTamperRejection(t *testing.T) {
	passphrase := []byte("0123456789abcdef0123456789abcdef")

	// Base database has one row.
	basePlain := makeSQLiteBytes(t, func(db *sql.DB) {
		if _, err := db.Exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, body TEXT); INSERT INTO items VALUES (1, 'from-base');`); err != nil {
			t.Fatal(err)
		}
	})
	// Updated database has two rows (we'll put its changed pages into an encrypted WAL!).
	updatedPlain := makeSQLiteBytes(t, func(db *sql.DB) {
		if _, err := db.Exec(`CREATE TABLE items(id INTEGER PRIMARY KEY, body TEXT); INSERT INTO items VALUES (1, 'from-base'), (2, 'from-wal');`); err != nil {
			t.Fatal(err)
		}
	})

	encBase, salt, encKey := encryptSQLiteSQLCipher4(t, basePlain, passphrase)
	hmacKey, err := deriveSQLCipherHMACKey(encKey, salt)
	if err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "sample.db")
	if err := os.WriteFile(dbPath, encBase, 0600); err != nil {
		t.Fatal(err)
	}

	// Build an encrypted WAL containing all pages of updatedPlain as a committed transaction,
	// plus a trailing uncommitted garbage frame for page 1 that must be ignored.
	updatedPages := uint32(len(updatedPlain) / sqlcipherPageSize)
	var frames []struct {
		pageNum    uint32
		commitSize uint32
		data       []byte
	}
	for p := uint32(1); p <= updatedPages; p++ {
		off := int(p-1) * sqlcipherPageSize
		encPage := encryptSQLCipherPage(t, updatedPlain[off:off+sqlcipherPageSize], p, salt, encKey, hmacKey)
		commit := uint32(0)
		if p == updatedPages {
			commit = updatedPages
		}
		frames = append(frames, struct {
			pageNum    uint32
			commitSize uint32
			data       []byte
		}{pageNum: p, commitSize: commit, data: encPage})
	}
	garbage := bytes.Repeat([]byte{0xff}, sqlcipherPageSize)
	walBytes := buildTestWAL(t, frames, &struct {
		pageNum uint32
		data    []byte
	}{pageNum: 1, data: garbage})
	if err := os.WriteFile(dbPath+"-wal", walBytes, 0600); err != nil {
		t.Fatal(err)
	}

	// Wrong key must fail HMAC verification.
	badKeys := &KeyMaterial{Passphrase: "wrong-passphrase"}
	if _, err := SnapshotSQLite(dbPath, "sample.db", t.TempDir(), badKeys); err == nil {
		t.Fatal("expected wrong passphrase to fail")
	}

	// Valid passphrase succeeds, populates DerivedKeys cache, and sees WAL row!
	keys := &KeyMaterial{Passphrase: string(passphrase)}
	snap, err := SnapshotSQLite(dbPath, "sample.db", t.TempDir(), keys)
	if err != nil {
		t.Fatalf("SnapshotSQLite with WAL failed: %v", err)
	}
	if keys.DerivedKeys[hex.EncodeToString(salt)] != hex.EncodeToString(encKey) {
		t.Fatal("expected derived key to be cached by salt")
	}
	db, err := openReadOnlySQLite(snap)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rows, err := db.Query("SELECT id, body FROM items ORDER BY id")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for rows.Next() {
		var id int
		var body string
		if err := rows.Scan(&id, &body); err != nil {
			t.Fatal(err)
		}
		got = append(got, fmt.Sprintf("%d:%s", id, body))
	}
	rows.Close()
	if len(got) != 2 || got[0] != "1:from-base" || got[1] != "2:from-wal" {
		t.Fatalf("expected WAL overlay rows, got %v", got)
	}

	// Tampering with ciphertext must be caught by HMAC verification.
	tampered := append([]byte(nil), encBase...)
	tampered[100] ^= 0x01
	tamperedPath := filepath.Join(dir, "tampered.db")
	if err := os.WriteFile(tamperedPath, tampered, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := SnapshotSQLite(tamperedPath, "tampered.db", t.TempDir(), &KeyMaterial{RawKeys: map[string]string{"tampered.db": hex.EncodeToString(encKey)}}); err == nil {
		t.Fatal("expected tampered ciphertext to fail HMAC check")
	}
}

func TestReadSnapshotEndToEndEncryptedWithZstdAndCursor(t *testing.T) {
	owner := "wxid_me"
	bob := "wxid_bob"
	room := "12345@chatroom"
	bobHash := md5.Sum([]byte(bob))
	roomHash := md5.Sum([]byte(room))
	bobTable := "Msg_" + hex.EncodeToString(bobHash[:])
	roomTable := "Msg_" + hex.EncodeToString(roomHash[:])

	zenc, err := zstd.NewWriter(nil)
	if err != nil {
		t.Fatal(err)
	}
	defer zenc.Close()
	compressedGroupMsg := zenc.EncodeAll([]byte(bob+":\nhello from zstd group"), nil)

	contactPlain := makeSQLiteBytes(t, func(db *sql.DB) {
		if _, err := db.Exec(`
			CREATE TABLE contact(username TEXT PRIMARY KEY, nick_name TEXT, remark TEXT, alias TEXT, flag INTEGER);
			INSERT INTO contact VALUES ('wxid_bob', 'Bob', 'Bobby', 'bob_handle', 0);
			INSERT INTO contact VALUES ('12345@chatroom', 'Team Chat', '', '', 0);
			CREATE TABLE chat_room(username TEXT PRIMARY KEY, ext_buffer BLOB);
		`); err != nil {
			t.Fatal(err)
		}
		ext := makeProtoRoomExt([][2]string{{bob, "Bob Display"}, {owner, "Me"}})
		if _, err := db.Exec(`INSERT INTO chat_room VALUES (?, ?)`, room, ext); err != nil {
			t.Fatal(err)
		}
	})

	sessionPlain := makeSQLiteBytes(t, func(db *sql.DB) {
		if _, err := db.Exec(`
			CREATE TABLE SessionTable(username TEXT PRIMARY KEY, is_top INTEGER, unread_count INTEGER);
			INSERT INTO SessionTable VALUES ('wxid_bob', 1, 2);
			INSERT INTO SessionTable VALUES ('12345@chatroom', 0, 0);
		`); err != nil {
			t.Fatal(err)
		}
	})

	msg0Plain := makeSQLiteBytes(t, func(db *sql.DB) {
		if _, err := db.Exec(fmt.Sprintf(`
			CREATE TABLE Name2Id(user_name TEXT);
			INSERT INTO Name2Id(rowid, user_name) VALUES (1, '%s'), (2, '%s'), (3, '%s');
			CREATE TABLE %s(
				local_id INTEGER PRIMARY KEY,
				server_id INTEGER,
				local_type INTEGER,
				create_time INTEGER,
				sort_seq INTEGER,
				real_sender_id INTEGER,
				status INTEGER,
				message_content BLOB,
				WCDB_CT_message_content INTEGER
			);
			INSERT INTO %s VALUES
				(1, 9001, 1, 1700000010, 1700000010001, 1, 3, 'hi me', 0),
				(2, 9002, 1, 1700000010, 1700000010002, 2, 2, 'hi bob', 0);
			CREATE TABLE %s(
				local_id INTEGER PRIMARY KEY,
				server_id INTEGER,
				local_type INTEGER,
				create_time INTEGER,
				sort_seq INTEGER,
				real_sender_id INTEGER,
				status INTEGER,
				message_content BLOB,
				WCDB_CT_message_content INTEGER
			);
		`, bob, owner, room, bobTable, bobTable, roomTable)); err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(fmt.Sprintf(`INSERT INTO %s VALUES (1, 9003, 1, 1700000020, 1700000020001, 1, 3, ?, 4)`, roomTable), compressedGroupMsg); err != nil {
			t.Fatal(err)
		}
	})

	dbStorage := filepath.Join(t.TempDir(), "db_storage")
	for _, sub := range []string{"contact", "session", "message"} {
		if err := os.MkdirAll(filepath.Join(dbStorage, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}

	rawKeyBytes := bytes.Repeat([]byte{0x42}, 32)
	keys := &KeyMaterial{RawKeys: map[string]string{}}
	writeEnc := func(rel string, plain []byte) {
		enc, _, derived := encryptSQLiteSQLCipher4(t, plain, rawKeyBytes)
		if err := os.WriteFile(filepath.Join(dbStorage, filepath.FromSlash(rel)), enc, 0600); err != nil {
			t.Fatal(err)
		}
		keys.RawKeys[rel] = hex.EncodeToString(derived)
	}
	writeEnc("contact/contact.db", contactPlain)
	writeEnc("session/session.db", sessionPlain)
	writeEnc("message/message_0.db", msg0Plain)

	snap, err := ReadSnapshot(context.Background(), owner, dbStorage, keys, nil)
	if err != nil {
		t.Fatalf("ReadSnapshot failed: %v", err)
	}
	if !snap.Contacts[bob].Pinned() || snap.Contacts[bob].Remark != "Bobby" {
		t.Fatalf("expected Bob pinned with remark Bobby, got %+v", snap.Contacts[bob])
	}
	if snap.Contacts[room].Members[bob] != "Bob Display" {
		t.Fatalf("expected chat_room ext_buffer member display name, got %+v", snap.Contacts[room].Members)
	}
	if len(snap.Messages) != 3 {
		t.Fatalf("expected 3 messages, got %d: %+v", len(snap.Messages), snap.Messages)
	}
	if snap.Messages[0].ID != "9001" || snap.Messages[0].Outgoing || snap.Messages[0].Text != "hi me" {
		t.Fatalf("unexpected msg 0: %+v", snap.Messages[0])
	}
	if snap.Messages[1].ID != "9002" || !snap.Messages[1].Outgoing || snap.Messages[1].Text != "hi bob" {
		t.Fatalf("unexpected msg 1: %+v", snap.Messages[1])
	}
	if snap.Messages[2].ID != "9003" || snap.Messages[2].Peer != room || snap.Messages[2].Sender != bob || snap.Messages[2].Text != "hello from zstd group" {
		t.Fatalf("unexpected zstd group msg: %+v", snap.Messages[2])
	}

	// Incremental read with returned cursor returns zero new messages.
	delta, err := ReadSnapshot(context.Background(), owner, dbStorage, keys, snap.Cursor)
	if err != nil {
		t.Fatal(err)
	}
	if len(delta.Messages) != 0 {
		t.Fatalf("expected 0 new messages with unchanged cursor, got %d", len(delta.Messages))
	}

	// Verify EncodeContact -> DecodeContact round-trip preserves remarks, pins, and room members.
	encoded := native.EncodeContact(snap.Contacts[room])
	decoded, err := native.DecodeContact(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if decoded.Username != room || decoded.Nickname != "Team Chat" || decoded.Members[bob] != "Bob Display" {
		t.Fatalf("EncodeContact round-trip mismatch: %+v", decoded)
	}
}

func TestLoadKeysJSONFormats(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "profile.keys.json")
	content := `{
		"version": 1,
		"account_key": "00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff",
		"db_keys": {
			"db_storage/contact/contact.db": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		}
	}`
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	km, err := LoadKeysJSONFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if km.Passphrase == "" || km.RawKeys["contact/contact.db"] == "" {
		t.Fatalf("unexpected parsed key material: %+v", km)
	}
}
