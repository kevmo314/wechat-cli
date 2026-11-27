package localwechat

import (
	"bytes"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

var sqliteHeader = []byte("SQLite format 3\x00")

// DBInfo describes one SQLite database discovered under WeChat's db_storage.
type DBInfo struct {
	RelPath   string `json:"rel_path"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	HasWAL    bool   `json:"has_wal"`
	WALSize   int64  `json:"wal_size,omitempty"`
	Encrypted bool   `json:"encrypted"`
	Salt      string `json:"salt,omitempty"`
}

// Installation describes a discovered local WeChat desktop account profile.
type Installation struct {
	Username       string   `json:"username"`
	AccountDirName string   `json:"account_dir_name"`
	XWeChatDir     string   `json:"xwechat_dir,omitempty"`
	FilesRoot      string   `json:"files_root,omitempty"`
	AccountDir     string   `json:"account_dir"`
	DBStorageDir   string   `json:"db_storage_dir"`
	KeyInfoDB      string   `json:"key_info_db,omitempty"`
	KeyInfoRows    int      `json:"key_info_rows,omitempty"`
	KeyInfoDat     string   `json:"key_info_dat,omitempty"`
	ActiveWAL      bool     `json:"active_wal"`
	Databases      []DBInfo `json:"databases"`
}

// DiscoverOptions narrows or overrides local WeChat discovery.
type DiscoverOptions struct {
	HomeDir    string
	XWeChatDir string
	DataDir    string
	Account    string
}

// Discover locates local WeChat 4.x desktop profiles without modifying or locking them.
func Discover(opts DiscoverOptions) ([]Installation, error) {
	home := opts.HomeDir
	if home == "" {
		var err error
		home, err = os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home directory: %w", err)
		}
	}
	xwechatDir := opts.XWeChatDir
	if xwechatDir == "" {
		xwechatDir = defaultXWeChatDir(home)
	}
	if xwechatDir != "" {
		if info, err := os.Stat(xwechatDir); err != nil || !info.IsDir() {
			if opts.XWeChatDir != "" {
				return nil, fmt.Errorf("xwechat directory not found: %s", opts.XWeChatDir)
			}
			xwechatDir = ""
		}
	}

	var roots []string
	seenRoots := map[string]bool{}
	addRoot := func(p string) {
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		if !seenRoots[clean] {
			seenRoots[clean] = true
			roots = append(roots, clean)
		}
	}

	if opts.DataDir != "" {
		direct, ok, err := inspectDirectDataDir(opts.DataDir, xwechatDir)
		if err != nil {
			return nil, err
		}
		if ok {
			if opts.Account != "" && !accountMatches(direct, opts.Account) {
				return nil, fmt.Errorf("account %q does not match %s", opts.Account, direct.Username)
			}
			return []Installation{direct}, nil
		}
		addRoot(opts.DataDir)
	} else {
		for _, configured := range readConfiguredRoots(xwechatDir, home) {
			addRoot(configured)
		}
		for _, candidate := range defaultFilesRoots(home) {
			addRoot(candidate)
		}
	}

	var results []Installation
	seenDBDirs := map[string]bool{}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		loginUsers := discoverLoginUsernames(xwechatDir, root)
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			name := entry.Name()
			if name == "all_users" || name == "WMPF" || strings.HasPrefix(name, ".") {
				continue
			}
			accountDir := filepath.Join(root, name)
			dbDir := filepath.Join(accountDir, "db_storage")
			info, err := os.Stat(dbDir)
			if err != nil || !info.IsDir() {
				continue
			}
			cleanDB := filepath.Clean(dbDir)
			if seenDBDirs[cleanDB] {
				continue
			}
			seenDBDirs[cleanDB] = true
			inst, err := buildInstallation(xwechatDir, root, accountDir, dbDir, loginUsers)
			if err != nil {
				continue
			}
			if opts.Account != "" && !accountMatches(inst, opts.Account) {
				continue
			}
			results = append(results, inst)
		}
	}
	sort.Slice(results, func(i, j int) bool {
		if results[i].Username == results[j].Username {
			return results[i].DBStorageDir < results[j].DBStorageDir
		}
		return results[i].Username < results[j].Username
	})
	return results, nil
}

func accountMatches(inst Installation, want string) bool {
	want = strings.TrimSpace(want)
	return want == "" || inst.Username == want || inst.AccountDirName == want
}

func defaultXWeChatDir(home string) string {
	switch runtime.GOOS {
	case "windows":
		if appdata := os.Getenv("APPDATA"); appdata != "" {
			return filepath.Join(appdata, "Tencent", "xwechat")
		}
		return filepath.Join(home, "AppData", "Roaming", "Tencent", "xwechat")
	case "darwin":
		return filepath.Join(home, "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "xwechat_files")
	default:
		return filepath.Join(home, ".xwechat")
	}
}

func defaultFilesRoots(home string) []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			filepath.Join(home, "Library", "Containers", "com.tencent.xinWeChat", "Data", "Documents", "xwechat_files"),
			filepath.Join(home, "Documents", "xwechat_files"),
		}
	case "windows":
		return []string{
			filepath.Join(home, "Documents", "xwechat_files"),
		}
	default:
		return []string{
			filepath.Join(home, "Documents", "xwechat_files"),
			filepath.Join(home, "Downloads", "xwechat_files"),
			filepath.Join(home, ".local", "share", "xwechat_files"),
			filepath.Join(home, "xwechat_files"),
		}
	}
}

// readConfiguredRoots parses ~/.xwechat/config/*.ini (e.g. "Appdata:Downloads").
func readConfiguredRoots(xwechatDir, home string) []string {
	if xwechatDir == "" {
		return nil
	}
	files, err := filepath.Glob(filepath.Join(xwechatDir, "config", "*.ini"))
	if err != nil {
		return nil
	}
	sort.Strings(files)
	var roots []string
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil || len(data) == 0 || len(data) > 4096 {
			continue
		}
		line := strings.TrimSpace(string(bytes.TrimRight(data, "\x00")))
		if line == "" {
			continue
		}
		resolved := resolveAppdataPointer(line, home)
		if resolved != "" {
			roots = append(roots, resolved)
		}
	}
	return roots
}

func resolveAppdataPointer(raw, home string) string {
	raw = strings.TrimSpace(raw)
	if value, ok := strings.CutPrefix(raw, "Appdata:"); ok {
		value = strings.TrimSpace(value)
		if value == "" {
			return ""
		}
		if filepath.IsAbs(value) {
			return ensureXWeChatFiles(value)
		}
		return ensureXWeChatFiles(filepath.Join(home, value))
	}
	if filepath.IsAbs(raw) {
		return ensureXWeChatFiles(raw)
	}
	return ""
}

func ensureXWeChatFiles(base string) string {
	clean := filepath.Clean(base)
	if filepath.Base(clean) == "xwechat_files" {
		return clean
	}
	return filepath.Join(clean, "xwechat_files")
}

func inspectDirectDataDir(dataDir, xwechatDir string) (Installation, bool, error) {
	clean := filepath.Clean(dataDir)
	info, err := os.Stat(clean)
	if err != nil {
		return Installation{}, false, fmt.Errorf("local WeChat data directory not found: %s", dataDir)
	}
	if !info.IsDir() {
		return Installation{}, false, fmt.Errorf("local WeChat data path is not a directory: %s", dataDir)
	}
	// Case 1: dataDir IS db_storage.
	if hasDBStorageLayout(clean) {
		accountDir := filepath.Dir(clean)
		root := filepath.Dir(accountDir)
		loginUsers := discoverLoginUsernames(xwechatDir, root)
		inst, err := buildInstallation(xwechatDir, root, accountDir, clean, loginUsers)
		return inst, true, err
	}
	// Case 2: dataDir IS an account directory containing db_storage/.
	dbDir := filepath.Join(clean, "db_storage")
	if st, err := os.Stat(dbDir); err == nil && st.IsDir() {
		root := filepath.Dir(clean)
		loginUsers := discoverLoginUsernames(xwechatDir, root)
		inst, err := buildInstallation(xwechatDir, root, clean, dbDir, loginUsers)
		return inst, true, err
	}
	// Case 3: dataDir is an xwechat_files root directory.
	return Installation{}, false, nil
}

func hasDBStorageLayout(dir string) bool {
	if filepath.Base(dir) == "db_storage" {
		return true
	}
	for _, sub := range []string{"contact/contact.db", "session/session.db", "message/message_0.db"} {
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(sub))); err == nil {
			return true
		}
	}
	return false
}

func discoverLoginUsernames(xwechatDir, filesRoot string) []string {
	seen := map[string]bool{}
	var users []string
	for _, dir := range []string{
		filepath.Join(filesRoot, "all_users", "login"),
		filepath.Join(xwechatDir, "login"),
	} {
		if dir == "" {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if e.IsDir() && !strings.HasPrefix(e.Name(), ".") && !seen[e.Name()] {
				seen[e.Name()] = true
				users = append(users, e.Name())
			}
		}
	}
	sort.Strings(users)
	return users
}

func inferUsername(accountDirName string, loginUsers []string) string {
	for _, u := range loginUsers {
		if accountDirName == u || strings.HasPrefix(accountDirName, u+"_") {
			return u
		}
	}
	if i := strings.LastIndexByte(accountDirName, '_'); i > 0 {
		suffix := accountDirName[i+1:]
		if len(suffix) == 4 && isHexString(suffix) {
			return accountDirName[:i]
		}
	}
	return accountDirName
}

func isHexString(s string) bool {
	if len(s) == 0 {
		return false
	}
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return true
}

func buildInstallation(xwechatDir, filesRoot, accountDir, dbDir string, loginUsers []string) (Installation, error) {
	dirName := filepath.Base(accountDir)
	username := inferUsername(dirName, loginUsers)
	inst := Installation{
		Username:       username,
		AccountDirName: dirName,
		XWeChatDir:     xwechatDir,
		FilesRoot:      filesRoot,
		AccountDir:     accountDir,
		DBStorageDir:   dbDir,
	}
	if filesRoot != "" {
		candidate := filepath.Join(filesRoot, "all_users", "login", username, "key_info.db")
		if _, err := os.Stat(candidate); err == nil {
			inst.KeyInfoDB = candidate
			inst.KeyInfoRows = countKeyInfoRows(candidate)
		}
	}
	if xwechatDir != "" {
		candidate := filepath.Join(xwechatDir, "login", username, "key_info.dat")
		if _, err := os.Stat(candidate); err == nil {
			inst.KeyInfoDat = candidate
		}
	}
	dbs, activeWAL, err := scanDatabases(dbDir)
	if err != nil {
		return inst, err
	}
	inst.Databases = dbs
	inst.ActiveWAL = activeWAL
	return inst, nil
}

func scanDatabases(dbDir string) ([]DBInfo, bool, error) {
	var dbs []DBInfo
	activeWAL := false
	err := filepath.WalkDir(dbDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".db") {
			return nil
		}
		rel, err := filepath.Rel(dbDir, path)
		if err != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if !isRelevantDB(rel) {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		db := DBInfo{
			RelPath: rel,
			Path:    path,
			Size:    info.Size(),
		}
		if walInfo, err := os.Stat(path + "-wal"); err == nil && !walInfo.IsDir() {
			db.HasWAL = true
			db.WALSize = walInfo.Size()
			if walInfo.Size() > 0 {
				activeWAL = true
			}
		}
		hdr, err := readHeaderBytes(path, 16)
		if err == nil && len(hdr) == 16 {
			if bytes.Equal(hdr, sqliteHeader) {
				db.Encrypted = false
			} else {
				db.Encrypted = true
				db.Salt = hex.EncodeToString(hdr)
			}
		}
		dbs = append(dbs, db)
		return nil
	})
	sort.Slice(dbs, func(i, j int) bool {
		return dbSortKey(dbs[i].RelPath) < dbSortKey(dbs[j].RelPath)
	})
	return dbs, activeWAL, err
}

func isRelevantDB(rel string) bool {
	switch rel {
	case "contact/contact.db", "session/session.db":
		return true
	}
	if strings.HasPrefix(rel, "message/message_") && strings.HasSuffix(rel, ".db") {
		suffix := strings.TrimSuffix(strings.TrimPrefix(rel, "message/message_"), ".db")
		_, err := strconv.Atoi(suffix)
		return err == nil
	}
	return false
}

func dbSortKey(rel string) string {
	switch rel {
	case "contact/contact.db":
		return "0:" + rel
	case "session/session.db":
		return "1:" + rel
	}
	if strings.HasPrefix(rel, "message/message_") && strings.HasSuffix(rel, ".db") {
		suffix := strings.TrimSuffix(strings.TrimPrefix(rel, "message/message_"), ".db")
		if n, err := strconv.Atoi(suffix); err == nil {
			return fmt.Sprintf("2:%06d", n)
		}
	}
	return "9:" + rel
}

func readHeaderBytes(path string, n int) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, n)
	k, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return nil, err
	}
	return buf[:k], nil
}

// countKeyInfoRows reads LoginKeyInfoTable count from a private temp snapshot
// so it never contends with WeChat's own SQLite locks.
func countKeyInfoRows(path string) int {
	tmp, err := os.MkdirTemp("", "wechat-keyinfo-*")
	if err != nil {
		return 0
	}
	defer os.RemoveAll(tmp)
	_ = os.Chmod(tmp, 0700)
	dst := filepath.Join(tmp, "key_info.db")
	for _, ext := range []string{"", "-wal", "-shm"} {
		src := path + ext
		data, err := os.ReadFile(src)
		if err != nil {
			if ext == "" {
				return 0
			}
			continue
		}
		if err := os.WriteFile(dst+ext, data, 0600); err != nil {
			return 0
		}
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(dst)+"?mode=ro")
	if err != nil {
		return 0
	}
	defer db.Close()
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM LoginKeyInfoTable").Scan(&count); err != nil {
		return 0
	}
	return count
}

// EncryptedCount returns how many relevant databases in the installation are encrypted.
func (inst Installation) EncryptedCount() int {
	n := 0
	for _, db := range inst.Databases {
		if db.Encrypted {
			n++
		}
	}
	return n
}
