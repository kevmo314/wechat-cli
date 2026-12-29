package cli

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

func importDesktop(ctx context.Context, s nativeStore, args []string) error {
	f := flags("import")
	self := f.String("self", "", "your WeChat username (defaults to the saved account)")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 1 {
		return errors.New("usage: wechat import [--self WXID] DB_STORAGE_OR_MESSAGE_DB")
	}
	lock, err := s.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	state, err := s.state()
	if err != nil {
		return err
	}
	owner := strings.TrimSpace(*self)
	if state.Account != nil {
		if owner != "" && owner != state.Account.Username {
			return errors.New("--self differs from the saved account")
		}
		owner = state.Account.Username
	}
	if owner == "" {
		return errors.New("provide --self WXID when importing without a saved account")
	}
	existing, err := s.chatSnapshot(owner)
	if err != nil {
		return err
	}
	d := desktopImport{record: nativeJournal{Owner: owner}, seen: map[string]bool{}, peers: map[string]string{}}
	for _, m := range existing.Messages {
		d.seen[m.ID] = true
	}
	if err = d.read(ctx, f.Arg(0)); err != nil {
		return err
	}
	for _, c := range d.contacts {
		if _, ok := existing.Contacts[c.Username]; !ok {
			d.record.ImportedContacts = append(d.record.ImportedContacts, c)
		}
	}
	if len(d.record.Messages)+len(d.record.ImportedContacts) > 0 {
		if err = s.journal(d.record); err != nil {
			return err
		}
	}
	fmt.Printf("Imported %d messages and %d contacts. Skipped %d duplicates and %d unresolved conversations.\n", len(d.record.Messages), len(d.record.ImportedContacts), d.duplicates, d.unresolved)
	return nil
}

type desktopImport struct {
	record                 nativeJournal
	contacts               []wechat.Contact
	seen                   map[string]bool
	peers                  map[string]string
	duplicates, unresolved int
	decoder                *zstd.Decoder
}

var shardName = regexp.MustCompile(`^(biz_)?message_[0-9]+\.db$`)

func (d *desktopImport) read(ctx context.Context, path string) error {
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	shards := []string{path}
	if info.IsDir() {
		dir := filepath.Join(path, "message")
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("expected a db_storage directory: %w", err)
		}
		shards = nil
		for _, entry := range entries {
			if shardName.MatchString(entry.Name()) {
				shards = append(shards, filepath.Join(dir, entry.Name()))
			}
		}
		if len(shards) == 0 {
			return errors.New("no message shards found in db_storage/message")
		}
		for _, aux := range []struct {
			file string
			read func(context.Context, *sql.DB) error
		}{
			{"contact/contact.db", d.readContacts}, {"session/session.db", d.readSessions},
		} {
			file := filepath.Join(path, aux.file)
			if _, err := os.Stat(file); errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err := readDesktopDB(ctx, file, aux.read); err != nil {
				return err
			}
		}
	}
	d.decoder, err = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(32<<20), zstd.WithDecoderConcurrency(1))
	if err != nil {
		return err
	}
	defer d.decoder.Close()
	// Sender rowids are local to each shard. Only share the username-to-table mapping.
	d.addPeer(d.record.Owner)
	for _, file := range shards {
		if err := readDesktopDB(ctx, file, d.readShard); err != nil {
			return err
		}
	}
	if d.unresolved > 0 && len(d.record.Messages)+d.duplicates == 0 {
		return errors.New("no conversations resolved; try importing db_storage with contacts and sessions")
	}
	return nil
}

func readDesktopDB(ctx context.Context, path string, read func(context.Context, *sql.DB) error) error {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	uri := url.URL{Scheme: "file", Path: p, RawQuery: "mode=ro&_pragma=trusted_schema(0)"}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return err
	}
	defer db.Close()
	if err = read(ctx, db); err != nil {
		return fmt.Errorf("%s: expected readable, decrypted WeChat 4.x SQLite data: %w", filepath.Base(path), err)
	}
	return nil
}

func (d *desktopImport) addPeer(name string) {
	if name != "" {
		d.peers[fmt.Sprintf("Msg_%x", md5.Sum([]byte(name)))] = name
	}
}

func (d *desktopImport) readContacts(ctx context.Context, db *sql.DB) error {
	rows, err := db.QueryContext(ctx, "SELECT username, coalesce(nick_name,''), coalesce(remark,''), coalesce(alias,'') FROM contact WHERE username <> ''")
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var c wechat.Contact
		if err := rows.Scan(&c.Username, &c.Nickname, &c.Remark, &c.Alias); err != nil {
			return err
		}
		d.addPeer(c.Username)
		d.contacts = append(d.contacts, c)
	}
	return rows.Err()
}

func (d *desktopImport) readSessions(ctx context.Context, db *sql.DB) error {
	return d.readNames(ctx, db, "SELECT username FROM SessionTable WHERE username IS NOT NULL")
}

func (d *desktopImport) readNames(ctx context.Context, db *sql.DB, query string) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		d.addPeer(name)
	}
	return rows.Err()
}

func (d *desktopImport) readShard(ctx context.Context, db *sql.DB) error {
	if err := d.readNames(ctx, db, "SELECT user_name FROM Name2Id WHERE user_name IS NOT NULL"); err != nil {
		return err
	}
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_schema WHERE type='table' AND name GLOB 'Msg_*' ORDER BY name")
	if err != nil {
		return err
	}
	defer rows.Close()
	var tables []string
	for rows.Next() {
		var table string
		if err := rows.Scan(&table); err != nil {
			return err
		}
		tables = append(tables, table)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, table := range tables {
		peer, ok := d.peers[table]
		if !ok {
			d.unresolved++
			continue
		}
		if err := d.readMessages(ctx, db, table, peer); err != nil {
			return fmt.Errorf("%s: %w", table, err)
		}
	}
	return nil
}

func (d *desktopImport) readMessages(ctx context.Context, db *sql.DB, table, peer string) error {
	// Only generated Msg_<hex> identifiers from the peer map reach this query.
	rows, err := db.QueryContext(ctx, `SELECT m.local_id, coalesce(m.server_id,0), m.local_type, m.create_time,
 coalesce(n.user_name,''), m.message_content, m.compress_content
 FROM "`+table+`" m LEFT JOIN Name2Id n ON n.rowid=m.real_sender_id
 ORDER BY m.sort_seq,m.local_id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var local, server, kind int64
		var sender string
		var body, compressed []byte
		m := wechat.Message{Peer: peer, From: peer, To: d.record.Owner}
		if err := rows.Scan(&local, &server, &kind, &m.Timestamp, &sender, &body, &compressed); err != nil {
			return err
		}
		m.ID = strconv.FormatUint(uint64(server), 10)
		if server == 0 {
			m.ID = fmt.Sprintf("desktop-%x", md5.Sum([]byte(fmt.Sprintf("%s/%d/%d/%s", peer, local, m.Timestamp, sender))))
		}
		if d.seen[m.ID] {
			d.duplicates++
			continue
		}
		d.seen[m.ID] = true
		m.Type = int32(kind)
		if len(compressed) > 0 {
			body = compressed
		}
		if bytes.HasPrefix(body, []byte{0x28, 0xb5, 0x2f, 0xfd}) {
			body, err = d.decoder.DecodeAll(body, nil)
			if err != nil {
				return fmt.Errorf("message %d: %w", local, err)
			}
		}
		if utf8.Valid(body) {
			m.Text = string(body)
		} else {
			m.Text = "[binary message]"
		}
		if sender == d.record.Owner {
			m.Outgoing = true
			m.From, m.To = m.To, m.From
		} else if strings.HasSuffix(peer, "@chatroom") && sender != "" && sender != peer {
			m.Sender = sender
			m.Text = strings.TrimPrefix(m.Text, sender+":\n")
		}
		d.record.Messages = append(d.record.Messages, m)
	}
	return rows.Err()
}
