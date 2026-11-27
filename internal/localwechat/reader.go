package localwechat

import (
	"bytes"
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode"

	"github.com/kevmo314/wechat-cli/internal/native"
	"github.com/klauspost/compress/zstd"
	_ "modernc.org/sqlite"
)

var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

// Snapshot holds contacts, sessions, and messages read from a local WeChat db_storage.
type Snapshot struct {
	Owner    string                    `json:"owner"`
	Contacts map[string]native.Contact `json:"contacts"`
	Messages []native.Message          `json:"messages"`
	Cursor   map[string]int64          `json:"cursor,omitempty"`
}

// Fingerprint records file sizes and mtimes for db_storage files so callers can skip
// re-decrypting databases when WeChat has not written anything new.
type Fingerprint map[string]string

// ComputeFingerprint stats relevant .db and .db-wal files without opening or locking them.
func ComputeFingerprint(dbStorageDir string) (Fingerprint, error) {
	dbs, _, err := scanDatabases(dbStorageDir)
	if err != nil {
		return nil, err
	}
	fp := Fingerprint{}
	for _, db := range dbs {
		if st, err := os.Stat(db.Path); err == nil {
			fp[db.RelPath] = fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
		}
		if st, err := os.Stat(db.Path + "-wal"); err == nil {
			fp[db.RelPath+"-wal"] = fmt.Sprintf("%d:%d", st.Size(), st.ModTime().UnixNano())
		}
	}
	return fp, nil
}

// Equal reports whether two fingerprints represent identical on-disk state.
func (f Fingerprint) Equal(other Fingerprint) bool {
	if len(f) != len(other) {
		return false
	}
	for k, v := range f {
		if other[k] != v {
			return false
		}
	}
	return true
}

// ReadSnapshot reads contacts, pinned session flags, and messages from dbStorageDir
// using read-only decrypted snapshots. If cursor is non-nil, only messages with
// local_id greater than cursor[relPath+":"+table] are returned, and nextCursor is updated.
func ReadSnapshot(ctx context.Context, owner, dbStorageDir string, keys *KeyMaterial, cursor map[string]int64) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	dbs, _, err := scanDatabases(dbStorageDir)
	if err != nil {
		return Snapshot{}, err
	}
	if len(dbs) == 0 {
		return Snapshot{}, fmt.Errorf("no WeChat databases found under %s", dbStorageDir)
	}

	tmpDir, err := os.MkdirTemp("", "wechat-local-snap-*")
	if err != nil {
		return Snapshot{}, err
	}
	defer os.RemoveAll(tmpDir)
	if err := os.Chmod(tmpDir, 0700); err != nil {
		return Snapshot{}, err
	}

	nextCursor := map[string]int64{}
	for k, v := range cursor {
		nextCursor[k] = v
	}

	contacts := map[string]native.Contact{}
	knownPeers := map[string]string{}
	registerPeer := func(username string) {
		if username == "" {
			return
		}
		sum := md5.Sum([]byte(username))
		knownPeers[hex.EncodeToString(sum[:])] = username
	}
	registerPeer(owner)
	registerPeer("filehelper")

	// 1. Read contact/contact.db first so contact names and room members are known.
	for _, dbInfo := range dbs {
		if dbInfo.RelPath != "contact/contact.db" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		snapPath, err := SnapshotSQLite(dbInfo.Path, dbInfo.RelPath, tmpDir, keys)
		if err != nil {
			return Snapshot{}, err
		}
		if err := readContactsDB(ctx, snapPath, contacts); err != nil {
			return Snapshot{}, err
		}
		for username := range contacts {
			registerPeer(username)
		}
	}

	// 2. Read session/session.db to capture pinned flags and any additional session usernames.
	for _, dbInfo := range dbs {
		if dbInfo.RelPath != "session/session.db" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		snapPath, err := SnapshotSQLite(dbInfo.Path, dbInfo.RelPath, tmpDir, keys)
		if err != nil {
			return Snapshot{}, err
		}
		if err := readSessionsDB(ctx, snapPath, contacts, registerPeer); err != nil {
			return Snapshot{}, err
		}
	}

	// 3. Read all message/message_N.db shards.
	var messages []native.Message
	seen := map[string]int{}
	zstdDec, err := zstd.NewReader(nil)
	if err != nil {
		return Snapshot{}, err
	}
	defer zstdDec.Close()

	for _, dbInfo := range dbs {
		if !strings.HasPrefix(dbInfo.RelPath, "message/message_") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return Snapshot{}, err
		}
		snapPath, err := SnapshotSQLite(dbInfo.Path, dbInfo.RelPath, tmpDir, keys)
		if err != nil {
			return Snapshot{}, err
		}
		shardMsgs, err := readMessageDB(ctx, snapPath, dbInfo.RelPath, owner, knownPeers, nextCursor, zstdDec)
		if err != nil {
			return Snapshot{}, err
		}
		for _, m := range shardMsgs {
			key := m.Peer + "/" + m.ID
			if idx, ok := seen[key]; ok {
				native.MergeMessageOrder(&messages[idx], m)
			} else {
				seen[key] = len(messages)
				messages = append(messages, m)
			}
		}
	}

	native.ProjectMessages(messages)
	native.SortMessages(messages)
	return Snapshot{
		Owner:    owner,
		Contacts: contacts,
		Messages: messages,
		Cursor:   nextCursor,
	}, nil
}

func openReadOnlySQLite(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+filepath.ToSlash(path)+"?mode=ro")
}

func tableNames(ctx context.Context, db *sql.DB) ([]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT name FROM sqlite_master WHERE type='table'")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

func findTable(names []string, candidates ...string) string {
	for _, want := range candidates {
		for _, n := range names {
			if strings.EqualFold(n, want) {
				return n
			}
		}
	}
	return ""
}

func tableColumns(ctx context.Context, db *sql.DB, table string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, fmt.Sprintf("PRAGMA table_info(%s)", quoteIdent(table)))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols := map[string]string{}
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull int
		var dflt sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		cols[strings.ToLower(name)] = name
	}
	return cols, rows.Err()
}

func pickColumn(cols map[string]string, candidates ...string) string {
	for _, want := range candidates {
		if actual, ok := cols[strings.ToLower(want)]; ok {
			return actual
		}
	}
	return ""
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func readContactsDB(ctx context.Context, path string, contacts map[string]native.Contact) error {
	db, err := openReadOnlySQLite(path)
	if err != nil {
		return err
	}
	defer db.Close()

	names, err := tableNames(ctx, db)
	if err != nil {
		return err
	}

	// Read strangers first so entries in the primary contact table take precedence.
	for _, candidate := range [][]string{{"stranger"}, {"contact", "rcontact"}} {
		tbl := findTable(names, candidate...)
		if tbl == "" {
			continue
		}
		if err := loadContactTable(ctx, db, tbl, contacts); err != nil {
			return err
		}
	}

	if roomTbl := findTable(names, "chat_room", "chatroom"); roomTbl != "" {
		if err := loadChatRoomsTable(ctx, db, roomTbl, contacts); err != nil {
			return err
		}
	}
	return nil
}

func loadContactTable(ctx context.Context, db *sql.DB, table string, contacts map[string]native.Contact) error {
	cols, err := tableColumns(ctx, db, table)
	if err != nil {
		return err
	}
	userCol := pickColumn(cols, "username", "user_name")
	if userCol == "" {
		return nil
	}
	nickCol := pickColumn(cols, "nick_name", "nickname")
	remarkCol := pickColumn(cols, "remark")
	aliasCol := pickColumn(cols, "alias")
	flagCol := pickColumn(cols, "flag", "bit_flag")

	expr := func(col, fallback string) string {
		if col == "" {
			return fallback
		}
		return "COALESCE(" + quoteIdent(col) + ", " + fallback + ")"
	}
	query := fmt.Sprintf("SELECT %s, %s, %s, %s, %s FROM %s",
		expr(userCol, "''"),
		expr(nickCol, "''"),
		expr(remarkCol, "''"),
		expr(aliasCol, "''"),
		expr(flagCol, "0"),
		quoteIdent(table),
	)
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var username, nick, remark, alias string
		var flag int64
		if err := rows.Scan(&username, &nick, &remark, &alias, &flag); err != nil {
			return err
		}
		if username == "" {
			continue
		}
		existing := contacts[username]
		c := native.Contact{
			Username: username,
			Nickname: firstNonEmpty(nick, existing.Nickname),
			Remark:   firstNonEmpty(remark, existing.Remark),
			Alias:    firstNonEmpty(alias, existing.Alias),
			Flags:    uint32(flag) | existing.Flags,
			FlagMask: existing.FlagMask | uint32(flag),
			Members:  existing.Members,
		}
		contacts[username] = c
	}
	return rows.Err()
}

func loadChatRoomsTable(ctx context.Context, db *sql.DB, table string, contacts map[string]native.Contact) error {
	cols, err := tableColumns(ctx, db, table)
	if err != nil {
		return err
	}
	userCol := pickColumn(cols, "username", "chat_room_name", "room_name")
	if userCol == "" {
		return nil
	}
	extCol := pickColumn(cols, "ext_buffer", "room_data")
	listCol := pickColumn(cols, "username_list", "member_list")
	if extCol == "" && listCol == "" {
		return nil
	}
	extExpr := "X''"
	if extCol != "" {
		extExpr = "COALESCE(" + quoteIdent(extCol) + ", X'')"
	}
	listExpr := "''"
	if listCol != "" {
		listExpr = "COALESCE(" + quoteIdent(listCol) + ", '')"
	}
	query := fmt.Sprintf("SELECT COALESCE(%s, ''), %s, %s FROM %s", quoteIdent(userCol), extExpr, listExpr, quoteIdent(table))
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var room string
		var ext []byte
		var memberList string
		if err := rows.Scan(&room, &ext, &memberList); err != nil {
			return err
		}
		if room == "" {
			continue
		}
		members := parseChatRoomExtBuffer(ext)
		if len(members) == 0 && memberList != "" {
			members = map[string]string{}
			for _, part := range strings.Split(memberList, ";") {
				part = strings.TrimSpace(part)
				if part != "" {
					members[part] = ""
				}
			}
		}
		if len(members) == 0 {
			continue
		}
		c := contacts[room]
		c.Username = room
		if c.Members == nil {
			c.Members = map[string]string{}
		}
		for u, display := range members {
			if display != "" || c.Members[u] == "" {
				c.Members[u] = display
			}
		}
		contacts[room] = c
	}
	return rows.Err()
}

// parseChatRoomExtBuffer extracts (username -> displayName) entries from WeChat's
// protobuf-encoded chat_room.ext_buffer without failing on unknown fields.
func parseChatRoomExtBuffer(data []byte) map[string]string {
	if len(data) == 0 {
		return nil
	}
	members := map[string]string{}
	walkProtoFields(data, func(fieldNum uint64, wireType byte, payload []byte) {
		if wireType != 2 || len(payload) == 0 {
			return
		}
		var user, display string
		walkProtoFields(payload, func(subNum uint64, subWire byte, subPayload []byte) {
			if subWire != 2 || len(subPayload) == 0 {
				return
			}
			switch subNum {
			case 1:
				if looksLikeWeChatID(subPayload) {
					user = string(subPayload)
				}
			case 2:
				if isPrintableUTF8(subPayload) {
					display = string(subPayload)
				}
			}
		})
		if user != "" {
			members[user] = display
		}
	})
	if len(members) == 0 {
		return nil
	}
	return members
}

func walkProtoFields(data []byte, fn func(fieldNum uint64, wireType byte, payload []byte)) {
	pos := 0
	for pos < len(data) {
		tag, n := readVarint(data[pos:])
		if n <= 0 {
			return
		}
		pos += n
		fieldNum := tag >> 3
		wireType := byte(tag & 7)
		switch wireType {
		case 0:
			_, vn := readVarint(data[pos:])
			if vn <= 0 {
				return
			}
			pos += vn
		case 1:
			if pos+8 > len(data) {
				return
			}
			pos += 8
		case 2:
			length, ln := readVarint(data[pos:])
			if ln <= 0 || pos+ln+int(length) > len(data) || int(length) < 0 {
				return
			}
			pos += ln
			fn(fieldNum, wireType, data[pos:pos+int(length)])
			pos += int(length)
		case 5:
			if pos+4 > len(data) {
				return
			}
			pos += 4
		default:
			return
		}
	}
}

func readVarint(b []byte) (uint64, int) {
	var v uint64
	for i := 0; i < len(b) && i < 10; i++ {
		v |= uint64(b[i]&0x7f) << (7 * i)
		if b[i]&0x80 == 0 {
			return v, i + 1
		}
	}
	return 0, 0
}

func looksLikeWeChatID(b []byte) bool {
	if len(b) < 2 || len(b) > 128 {
		return false
	}
	for _, c := range b {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}

func isPrintableUTF8(b []byte) bool {
	if len(b) == 0 || len(b) > 256 {
		return false
	}
	s := string(b)
	for _, r := range s {
		if r == unicode.ReplacementChar || (unicode.IsControl(r) && r != '\t') {
			return false
		}
	}
	return true
}

func readSessionsDB(ctx context.Context, path string, contacts map[string]native.Contact, registerPeer func(string)) error {
	db, err := openReadOnlySQLite(path)
	if err != nil {
		return err
	}
	defer db.Close()

	names, err := tableNames(ctx, db)
	if err != nil {
		return err
	}
	tbl := findTable(names, "SessionTable", "session")
	if tbl == "" {
		return nil
	}
	cols, err := tableColumns(ctx, db, tbl)
	if err != nil {
		return err
	}
	userCol := pickColumn(cols, "username", "user_name")
	if userCol == "" {
		return nil
	}
	topCol := pickColumn(cols, "is_top", "is_pinned", "is_stick_top")
	flagCol := pickColumn(cols, "flag", "status")

	topExpr := "0"
	if topCol != "" {
		topExpr = "COALESCE(" + quoteIdent(topCol) + ", 0)"
	}
	flagExpr := "0"
	if flagCol != "" {
		flagExpr = "COALESCE(" + quoteIdent(flagCol) + ", 0)"
	}
	query := fmt.Sprintf("SELECT COALESCE(%s, ''), %s, %s FROM %s", quoteIdent(userCol), topExpr, flagExpr, quoteIdent(tbl))
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var username string
		var isTop, flag int64
		if err := rows.Scan(&username, &isTop, &flag); err != nil {
			return err
		}
		if username == "" {
			continue
		}
		registerPeer(username)
		if isTop != 0 || (flag&0x800) != 0 {
			c := contacts[username]
			c.Username = username
			c.Flags |= 0x800
			c.FlagMask |= 0x800
			contacts[username] = c
		}
	}
	return rows.Err()
}

func readMessageDB(ctx context.Context, path, relPath, owner string, knownPeers map[string]string, cursor map[string]int64, zstdDec *zstd.Decoder) ([]native.Message, error) {
	db, err := openReadOnlySQLite(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	names, err := tableNames(ctx, db)
	if err != nil {
		return nil, err
	}

	idToName := map[int64]string{}
	if n2i := findTable(names, "Name2Id"); n2i != "" {
		cols, err := tableColumns(ctx, db, n2i)
		if err != nil {
			return nil, err
		}
		nameCol := pickColumn(cols, "user_name", "username")
		if nameCol != "" {
			rows, err := db.QueryContext(ctx, fmt.Sprintf("SELECT rowid, COALESCE(%s, '') FROM %s", quoteIdent(nameCol), quoteIdent(n2i)))
			if err != nil {
				return nil, err
			}
			for rows.Next() {
				var rowid int64
				var uname string
				if err := rows.Scan(&rowid, &uname); err != nil {
					rows.Close()
					return nil, err
				}
				if uname != "" {
					idToName[rowid] = uname
					sum := md5.Sum([]byte(uname))
					knownPeers[hex.EncodeToString(sum[:])] = uname
				}
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
		}
	}

	var msgTables []string
	for _, name := range names {
		if strings.HasPrefix(name, "Msg_") || strings.HasPrefix(name, "msg_") {
			msgTables = append(msgTables, name)
		}
	}
	sort.Strings(msgTables)

	var result []native.Message
	for _, tbl := range msgTables {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hash := strings.ToLower(tbl[4:])
		peer := knownPeers[hash]
		if peer == "" {
			peer = tbl
		}
		cursorKey := relPath + ":" + tbl
		sinceLocalID := cursor[cursorKey]

		msgs, maxLocalID, err := readMessageTable(ctx, db, relPath, tbl, peer, owner, idToName, sinceLocalID, zstdDec)
		if err != nil {
			return nil, err
		}
		if maxLocalID > sinceLocalID {
			cursor[cursorKey] = maxLocalID
		}
		result = append(result, msgs...)
	}
	return result, nil
}

func readMessageTable(ctx context.Context, db *sql.DB, relPath, table, peer, owner string, idToName map[int64]string, sinceLocalID int64, zstdDec *zstd.Decoder) ([]native.Message, int64, error) {
	cols, err := tableColumns(ctx, db, table)
	if err != nil {
		return nil, sinceLocalID, err
	}
	localIDCol := pickColumn(cols, "local_id", "localId", "msgId")
	serverIDCol := pickColumn(cols, "server_id", "svrId", "msgSvrId")
	typeCol := pickColumn(cols, "local_type", "type")
	timeCol := pickColumn(cols, "create_time", "createTime")
	seqCol := pickColumn(cols, "sort_seq", "server_seq")
	senderCol := pickColumn(cols, "real_sender_id")
	statusCol := pickColumn(cols, "status", "des")
	contentCol := pickColumn(cols, "message_content", "content")
	ctCol := pickColumn(cols, "wcdb_ct_message_content")
	if contentCol == "" || timeCol == "" {
		return nil, sinceLocalID, nil
	}

	colOr := func(col, def string) string {
		if col == "" {
			return def
		}
		return "COALESCE(" + quoteIdent(col) + ", " + def + ")"
	}

	where := ""
	var queryArgs []any
	if localIDCol != "" && sinceLocalID > 0 {
		where = fmt.Sprintf(" WHERE %s > ?", quoteIdent(localIDCol))
		queryArgs = append(queryArgs, sinceLocalID)
	}
	orderBy := ""
	if localIDCol != "" {
		orderBy = " ORDER BY " + quoteIdent(localIDCol) + " ASC"
	} else {
		orderBy = " ORDER BY " + quoteIdent(timeCol) + " ASC"
	}

	query := fmt.Sprintf("SELECT %s, %s, %s, %s, %s, %s, %s, %s, %s FROM %s%s%s",
		colOr(localIDCol, "rowid"),
		colOr(serverIDCol, "0"),
		colOr(typeCol, "1"),
		colOr(timeCol, "0"),
		colOr(seqCol, "0"),
		colOr(senderCol, "0"),
		colOr(statusCol, "0"),
		colOr(contentCol, "''"),
		colOr(ctCol, "0"),
		quoteIdent(table),
		where,
		orderBy,
	)

	rows, err := db.QueryContext(ctx, query, queryArgs...)
	if err != nil {
		return nil, sinceLocalID, err
	}
	defer rows.Close()

	maxLocalID := sinceLocalID
	isGroup := strings.HasSuffix(peer, "@chatroom")
	var msgs []native.Message
	for rows.Next() {
		var localID, serverID, createTime, sortSeq, realSenderID, status, ct int64
		var localType int32
		var rawContent any
		if err := rows.Scan(&localID, &serverID, &localType, &createTime, &sortSeq, &realSenderID, &status, &rawContent, &ct); err != nil {
			return nil, maxLocalID, err
		}
		if localID > maxLocalID {
			maxLocalID = localID
		}
		text, err := decodeContentValue(rawContent, ct, zstdDec)
		if err != nil {
			// Retain undecodable content safely as empty text rather than failing the whole shard.
			text = ""
		}

		sender := idToName[realSenderID]
		outgoing := false
		if owner != "" && sender != "" {
			outgoing = sender == owner
		} else if status == 2 {
			outgoing = true
		}

		from := peer
		to := owner
		if outgoing {
			from = owner
			to = peer
		}
		// Strip leading "wxid:\n" prefix in group messages when we already resolved the sender.
		if isGroup && !outgoing {
			if prefixSender, body, ok := strings.Cut(text, ":\n"); ok && len(prefixSender) > 0 && len(prefixSender) <= 256 && !strings.ContainsAny(prefixSender, "<>:/ ") {
				if sender == "" {
					sender = prefixSender
				}
				if prefixSender == sender {
					text = body
				}
			}
		}

		id := ""
		if serverID > 0 {
			id = strconv.FormatInt(serverID, 10)
		} else {
			id = fmt.Sprintf("local-%s-%s-%d", filepath.Base(relPath), table, localID)
		}

		seq := deriveMessageSequence(createTime, sortSeq, localID)
		ts := uint32(0)
		if createTime > 0 && createTime <= 0xffffffff {
			ts = uint32(createTime)
		}

		msg := native.Message{
			ID:        id,
			From:      from,
			To:        to,
			Peer:      peer,
			Sender:    sender,
			Type:      localType,
			Text:      text,
			Timestamp: ts,
			Sequence:  seq,
			Outgoing:  outgoing,
		}
		if !isGroup || outgoing {
			// Keep Sender populated only for incoming group messages, matching native.DecodeMessage.
			msg.Sender = ""
		}
		native.NormalizeMessage(&msg)
		msgs = append(msgs, msg)
	}
	return msgs, maxLocalID, rows.Err()
}

func decodeContentValue(raw any, compressionType int64, zstdDec *zstd.Decoder) (string, error) {
	switch v := raw.(type) {
	case nil:
		return "", nil
	case string:
		b := []byte(v)
		if compressionType == 4 || bytes.HasPrefix(b, zstdMagic) {
			out, err := zstdDec.DecodeAll(b, nil)
			if err != nil {
				return "", err
			}
			return string(out), nil
		}
		return v, nil
	case []byte:
		if compressionType == 4 || bytes.HasPrefix(v, zstdMagic) {
			out, err := zstdDec.DecodeAll(v, nil)
			if err != nil {
				return "", err
			}
			return string(out), nil
		}
		return string(v), nil
	default:
		return fmt.Sprint(v), nil
	}
}

func deriveMessageSequence(createTime, sortSeq, localID int64) uint32 {
	if sortSeq > 0 {
		if createTime > 0 {
			base := createTime * 1000
			if sortSeq >= base && sortSeq-base < 0xffffffff {
				return uint32(sortSeq-base) + 1
			}
		}
		if sortSeq <= 0xffffffff {
			return uint32(sortSeq)
		}
		return uint32(sortSeq%1000000) + 1
	}
	if localID > 0 && localID <= 0xffffffff {
		return uint32(localID)
	}
	return 0
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}
