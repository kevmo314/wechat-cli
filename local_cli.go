package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/term"
	"github.com/gofrs/flock"
	"github.com/kevmo314/wechat-cli/internal/localwechat"
	"github.com/kevmo314/wechat-cli/internal/native"
)

const localProfileName = "local"

type localLinkState struct {
	Username     string                  `json:"username"`
	AccountDir   string                  `json:"account_dir"`
	DBStorageDir string                  `json:"db_storage_dir"`
	XWeChatDir   string                  `json:"xwechat_dir,omitempty"`
	FilesRoot    string                  `json:"files_root,omitempty"`
	KeyInfoDB    string                  `json:"key_info_db,omitempty"`
	KeyInfoDat   string                  `json:"key_info_dat,omitempty"`
	Keys         localwechat.KeyMaterial `json:"keys,omitempty"`
	Cursor       map[string]int64        `json:"cursor,omitempty"`
	LinkedAt     int64                   `json:"linked_at"`
}

type localStore struct{ dir string }

func openLocalStore(s Store) (localStore, error) {
	l := localStore{filepath.Join(s.Dir, "local")}
	if err := os.MkdirAll(l.dir, 0700); err != nil {
		return l, err
	}
	return l, os.Chmod(l.dir, 0700)
}

func (s localStore) load(name string, value any) error {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return err
	}
	if err = json.Unmarshal(data, value); err != nil {
		return fmt.Errorf("invalid local %s", name)
	}
	return nil
}

func (s localStore) save(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	path := filepath.Join(s.dir, name)
	f, err := os.CreateTemp(filepath.Dir(path), ".local-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	return syncDirectory(filepath.Dir(path))
}

func (s localStore) lock(ctx context.Context) (*flock.Flock, error) {
	path := filepath.Join(s.dir, "state.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	l := flock.New(path)
	ok, err := l.TryLockContext(ctx, 100*time.Millisecond)
	if err != nil {
		l.Close()
		return nil, err
	}
	if !ok {
		l.Close()
		return nil, errors.New("local link state is busy")
	}
	return l, nil
}

func (s localStore) link() (*localLinkState, error) {
	var state localLinkState
	err := s.load("link.json", &state)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if state.DBStorageDir == "" {
		return nil, errors.New("invalid local link: missing db_storage_dir")
	}
	return &state, nil
}

func (s localStore) remove() error {
	for _, name := range []string{"link.json", "drafts.json"} {
		if err := os.Remove(filepath.Join(s.dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func loadLocalKeyFlags(keyArg, keyFile, keysFile string, existing *localwechat.KeyMaterial) (localwechat.KeyMaterial, error) {
	var km localwechat.KeyMaterial
	if existing != nil {
		km.Passphrase = existing.Passphrase
		if len(existing.RawKeys) > 0 {
			km.RawKeys = make(map[string]string, len(existing.RawKeys))
			for k, v := range existing.RawKeys {
				km.RawKeys[k] = v
			}
		}
		if len(existing.DerivedKeys) > 0 {
			km.DerivedKeys = make(map[string]string, len(existing.DerivedKeys))
			for k, v := range existing.DerivedKeys {
				km.DerivedKeys[k] = v
			}
		}
	}
	if keysFile == "" && km.Empty() {
		keysFile = strings.TrimSpace(os.Getenv("WECHAT_LOCAL_KEYS_FILE"))
	}
	if keysFile != "" {
		loaded, err := localwechat.LoadKeysJSONFile(keysFile)
		if err != nil {
			return km, err
		}
		if loaded.Passphrase != "" {
			km.Passphrase = loaded.Passphrase
		}
		if len(loaded.RawKeys) > 0 {
			if km.RawKeys == nil {
				km.RawKeys = map[string]string{}
			}
			for k, v := range loaded.RawKeys {
				km.RawKeys[k] = v
			}
		}
		km.DerivedKeys = nil
	}
	if keyFile != "" {
		if keyArg != "" {
			return km, errors.New("use either --key or --key-file")
		}
		val, err := localwechat.LoadKeyFile(keyFile)
		if err != nil {
			return km, err
		}
		km.Passphrase = val
		km.DerivedKeys = nil
	} else if keyArg != "" {
		km.Passphrase = strings.TrimSpace(keyArg)
		km.DerivedKeys = nil
	} else if km.Empty() {
		if env := strings.TrimSpace(os.Getenv("WECHAT_LOCAL_KEY")); env != "" {
			km.Passphrase = env
		}
	}
	return km, nil
}

func selectLocalInstallation(opts localwechat.DiscoverOptions) (localwechat.Installation, error) {
	if opts.DataDir == "" {
		opts.DataDir = strings.TrimSpace(os.Getenv("WECHAT_LOCAL_DATA_DIR"))
	}
	if opts.Account == "" {
		opts.Account = strings.TrimSpace(os.Getenv("WECHAT_LOCAL_ACCOUNT"))
	}
	found, err := localwechat.Discover(opts)
	if err != nil {
		return localwechat.Installation{}, err
	}
	if len(found) == 0 {
		return localwechat.Installation{}, errors.New("no local WeChat desktop profile found; set WECHAT_LOCAL_DATA_DIR or run `wechat --profile local login --data-dir DIR`")
	}
	if len(found) > 1 {
		var names []string
		for _, inst := range found {
			names = append(names, inst.Username)
		}
		return localwechat.Installation{}, fmt.Errorf("multiple local WeChat accounts found (%s); set WECHAT_LOCAL_ACCOUNT or pass --account WXID", strings.Join(names, ", "))
	}
	return found[0], nil
}

func linkLocalCommand(ctx context.Context, baseStore, nativeTarget Store, args []string) error {
	f := flags("link-local")
	detect := f.Bool("detect", false, "detect local WeChat installations and print JSON without saving")
	xwechatDir := f.String("xwechat-dir", "", "override ~/.xwechat config directory")
	dataDir := f.String("data-dir", "", "override xwechat_files, account directory, or db_storage path")
	acct := f.String("account", "", "select a specific local WeChat account ID")
	key := f.String("key", "", "SQLCipher 4 passphrase or 64-hex raw key (or set WECHAT_LOCAL_KEY)")
	keyFile := f.String("key-file", "", "read SQLCipher 4 passphrase/key from a private file")
	keysFile := f.String("keys-file", "", "read per-DB keys JSON (e.g. profile.keys.json)")
	doImport := f.Bool("import", false, "also import local contacts and history into the active native profile archive")
	asJSON := f.Bool("json", false, "print link status as JSON")
	if err := parse(f, args); err != nil {
		return err
	}

	opts := localwechat.DiscoverOptions{
		XWeChatDir: *xwechatDir,
		DataDir:    *dataDir,
		Account:    *acct,
	}
	if *detect {
		found, err := localwechat.Discover(opts)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"installations": found,
			"count":         len(found),
		})
	}

	inst, err := selectLocalInstallation(opts)
	if err != nil {
		return err
	}

	ls, err := openLocalStore(baseStore)
	if err != nil {
		return err
	}
	lock, err := ls.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()

	var existingKeys *localwechat.KeyMaterial
	var existingCursor map[string]int64
	if prev, err := ls.link(); err == nil && prev != nil && prev.DBStorageDir == inst.DBStorageDir {
		existingKeys = &prev.Keys
		existingCursor = prev.Cursor
	}

	keys, err := loadLocalKeyFlags(*key, *keyFile, *keysFile, existingKeys)
	if err != nil {
		return err
	}

	encryptedTotal := inst.EncryptedCount()
	unlocked := 0
	plain := len(inst.Databases) - encryptedTotal
	if encryptedTotal == 0 || !keys.Empty() {
		unlocked, plain, err = localwechat.VerifyInstallation(inst, &keys)
		if err != nil {
			return err
		}
	}

	state := localLinkState{
		Username:     inst.Username,
		AccountDir:   inst.AccountDir,
		DBStorageDir: inst.DBStorageDir,
		XWeChatDir:   inst.XWeChatDir,
		FilesRoot:    inst.FilesRoot,
		KeyInfoDB:    inst.KeyInfoDB,
		KeyInfoDat:   inst.KeyInfoDat,
		Keys:         keys,
		Cursor:       existingCursor,
		LinkedAt:     time.Now().Unix(),
	}
	if err := ls.save("link.json", state); err != nil {
		return err
	}

	var importedMsgs, importedContacts int
	if *doImport {
		if encryptedTotal > 0 && keys.Empty() {
			return errors.New("linked local WeChat metadata, but --import requires a DB key (--key, --key-file, --keys-file, or WECHAT_LOCAL_KEY)")
		}
		importedMsgs, importedContacts, err = importLocalIntoNative(ctx, &state, nativeTarget)
		if err != nil {
			return err
		}
	}

	if *asJSON {
		out := map[string]any{
			"linked":              true,
			"read_only":           true,
			"username":            state.Username,
			"db_storage_dir":      state.DBStorageDir,
			"xwechat_dir":         state.XWeChatDir,
			"active_wal":          inst.ActiveWAL,
			"databases_total":     len(inst.Databases),
			"databases_encrypted": encryptedTotal,
			"databases_unlocked":  unlocked + plain,
			"key_configured":      !keys.Empty(),
		}
		if *doImport {
			out["imported_messages"] = importedMsgs
			out["imported_contacts"] = importedContacts
		}
		return json.NewEncoder(os.Stdout).Encode(out)
	}

	fmt.Printf("Linked local WeChat account %s (%s)\n", state.Username, state.DBStorageDir)
	fmt.Printf("Mode: read-only snapshot (your running WeChat desktop app is never stopped or displaced)\n")
	if encryptedTotal > 0 && keys.Empty() {
		fmt.Printf("Databases: %d found (%d encrypted, key not configured yet)\n", len(inst.Databases), encryptedTotal)
		fmt.Println("Next step: unlock encrypted db_storage with --key-file FILE, --keys-file profile.keys.json, --key HEX, or WECHAT_LOCAL_KEY.")
	} else {
		fmt.Printf("Databases: %d verified (%d encrypted unlocked, %d plaintext)\n", len(inst.Databases), unlocked, plain)
		fmt.Println("Use `wechat --profile local`, `wechat --profile local history`, or `wechat --profile local read --follow`.")
	}
	if *doImport {
		fmt.Printf("Imported %d new messages and %d contacts into native archive (%s).\n", importedMsgs, importedContacts, nativeTarget.Dir)
	}
	return nil
}

func importLocalCommand(ctx context.Context, baseStore, nativeTarget Store, args []string) error {
	f := flags("import-local")
	xwechatDir := f.String("xwechat-dir", "", "override ~/.xwechat config directory")
	dataDir := f.String("data-dir", "", "override xwechat_files, account directory, or db_storage path")
	acct := f.String("account", "", "select a specific local WeChat account ID")
	key := f.String("key", "", "SQLCipher 4 passphrase or 64-hex raw key (or set WECHAT_LOCAL_KEY)")
	keyFile := f.String("key-file", "", "read SQLCipher 4 passphrase/key from a private file")
	keysFile := f.String("keys-file", "", "read per-DB keys JSON (e.g. profile.keys.json)")
	asJSON := f.Bool("json", false, "print import summary as JSON")
	if err := parse(f, args); err != nil {
		return err
	}

	link, err := resolveActiveLocalLink(baseStore, *xwechatDir, *dataDir, *acct, *key, *keyFile, *keysFile)
	if err != nil {
		return err
	}
	msgs, contacts, err := importLocalIntoNative(ctx, link, nativeTarget)
	if err != nil {
		return err
	}
	if *asJSON {
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"username":          link.Username,
			"imported_messages": msgs,
			"imported_contacts": contacts,
			"target_dir":        nativeTarget.Dir,
		})
	}
	fmt.Printf("Imported %d new messages and %d contacts from local WeChat (%s) into %s.\n", msgs, contacts, link.Username, nativeTarget.Dir)
	return nil
}

func resolveActiveLocalLink(baseStore Store, xwechatDir, dataDir, acct, key, keyFile, keysFile string) (*localLinkState, error) {
	ls, err := openLocalStore(baseStore)
	if err != nil {
		return nil, err
	}
	saved, err := ls.link()
	if err != nil {
		return nil, err
	}
	if saved != nil && xwechatDir == "" && dataDir == "" && acct == "" {
		keys, err := loadLocalKeyFlags(key, keyFile, keysFile, &saved.Keys)
		if err != nil {
			return nil, err
		}
		saved.Keys = keys
		return saved, nil
	}
	inst, err := selectLocalInstallation(localwechat.DiscoverOptions{
		XWeChatDir: xwechatDir,
		DataDir:    dataDir,
		Account:    acct,
	})
	if err != nil {
		return nil, err
	}
	var existingKeys *localwechat.KeyMaterial
	if saved != nil && saved.DBStorageDir == inst.DBStorageDir {
		existingKeys = &saved.Keys
	}
	keys, err := loadLocalKeyFlags(key, keyFile, keysFile, existingKeys)
	if err != nil {
		return nil, err
	}
	return &localLinkState{
		Username:     inst.Username,
		AccountDir:   inst.AccountDir,
		DBStorageDir: inst.DBStorageDir,
		XWeChatDir:   inst.XWeChatDir,
		FilesRoot:    inst.FilesRoot,
		KeyInfoDB:    inst.KeyInfoDB,
		KeyInfoDat:   inst.KeyInfoDat,
		Keys:         keys,
	}, nil
}

func importLocalIntoNative(ctx context.Context, link *localLinkState, nativeTarget Store) (importedMsgs, importedContacts int, err error) {
	snap, err := localwechat.ReadSnapshot(ctx, link.Username, link.DBStorageDir, &link.Keys, nil)
	if err != nil {
		return 0, 0, err
	}
	ns, err := openNativeStore(nativeTarget)
	if err != nil {
		return 0, 0, err
	}
	lock, err := ns.lock(ctx)
	if err != nil {
		return 0, 0, err
	}
	defer lock.Close()

	state, err := ns.state()
	if err != nil {
		return 0, 0, err
	}
	owner := link.Username
	if state.Account != nil && state.Account.Username != "" {
		if state.Account.Username != link.Username {
			return 0, 0, fmt.Errorf("local WeChat account %q does not match logged-in native account %q", link.Username, state.Account.Username)
		}
		owner = state.Account.Username
	}

	existing, err := ns.history(owner)
	if err != nil {
		return 0, 0, err
	}
	seen := map[string]bool{}
	for _, m := range existing {
		seen[m.ID] = true
	}
	var fresh []native.Message
	for _, m := range snap.Messages {
		if !seen[m.ID] {
			seen[m.ID] = true
			fresh = append(fresh, m)
		}
	}

	var cmds []native.SyncCommand
	contactNames := make([]string, 0, len(snap.Contacts))
	for u := range snap.Contacts {
		contactNames = append(contactNames, u)
	}
	sort.Strings(contactNames)
	for _, u := range contactNames {
		c := snap.Contacts[u]
		if c.Username == "" {
			continue
		}
		cmds = append(cmds, native.SyncCommand{ID: 2, Payload: native.EncodeContact(c)})
	}
	if len(fresh) == 0 && len(cmds) == 0 {
		return 0, 0, nil
	}
	if err := ns.journal(nativeJournal{
		Owner:    owner,
		Batch:    native.SyncBatch{Commands: cmds},
		Messages: fresh,
	}); err != nil {
		return 0, 0, err
	}
	return len(fresh), len(cmds), nil
}

func localCommand(ctx context.Context, baseStore Store, command string, args []string) error {
	switch command {
	case "link-local", "login":
		return linkLocalCommand(ctx, baseStore, baseStore, args)
	case "tui":
		return localTUI(ctx, baseStore, args)
	case "status":
		if err := parse(flags("status"), args); err != nil {
			return err
		}
		return localStatus(baseStore)
	case "contacts":
		return localContacts(ctx, baseStore, args)
	case "history":
		return localHistory(ctx, baseStore, args)
	case "read":
		return localRead(ctx, baseStore, args)
	case "wait":
		return localWait(ctx, baseStore, args)
	case "logout", "unlink-local":
		if err := parse(flags(command), args); err != nil {
			return err
		}
		ls, err := openLocalStore(baseStore)
		if err != nil {
			return err
		}
		lock, err := ls.lock(ctx)
		if err != nil {
			return err
		}
		defer lock.Close()
		if err := ls.remove(); err != nil {
			return err
		}
		fmt.Println("Local WeChat link removed. Your WeChat desktop installation and files were not modified.")
		return nil
	case "send", "mark-read", "translate", "attachment":
		return fmt.Errorf("%s is unavailable with --backend local (read-only so your running WeChat desktop app is not displaced); use --profile tablet with `wechat import-local` for live actions alongside desktop WeChat", command)
	default:
		return fmt.Errorf("unknown local command %q; use wechat --help", command)
	}
}

func requireLinkedLocal(baseStore Store) (localStore, *localLinkState, error) {
	ls, err := openLocalStore(baseStore)
	if err != nil {
		return ls, nil, err
	}
	link, err := ls.link()
	if err != nil {
		return ls, nil, err
	}
	if link != nil {
		if link.Keys.Empty() {
			if km, err := loadLocalKeyFlags("", "", "", &link.Keys); err == nil {
				link.Keys = km
			}
		}
		return ls, link, nil
	}
	// Auto-discover the local WeChat desktop profile without requiring an explicit link step.
	inst, err := selectLocalInstallation(localwechat.DiscoverOptions{})
	if err != nil {
		return ls, nil, err
	}
	keys, err := loadLocalKeyFlags("", "", "", nil)
	if err != nil {
		return ls, nil, err
	}
	return ls, &localLinkState{
		Username:     inst.Username,
		AccountDir:   inst.AccountDir,
		DBStorageDir: inst.DBStorageDir,
		XWeChatDir:   inst.XWeChatDir,
		FilesRoot:    inst.FilesRoot,
		KeyInfoDB:    inst.KeyInfoDB,
		KeyInfoDat:   inst.KeyInfoDat,
		Keys:         keys,
	}, nil
}

func localStatus(baseStore Store) error {
	ls, err := openLocalStore(baseStore)
	if err != nil {
		return err
	}
	link, err := ls.link()
	if err != nil {
		return err
	}
	autoDetected := false
	if link == nil {
		detected, _ := localwechat.Discover(localwechat.DiscoverOptions{
			DataDir: strings.TrimSpace(os.Getenv("WECHAT_LOCAL_DATA_DIR")),
			Account: strings.TrimSpace(os.Getenv("WECHAT_LOCAL_ACCOUNT")),
		})
		if len(detected) != 1 {
			return json.NewEncoder(os.Stdout).Encode(map[string]any{
				"backend":        "local",
				"linked":         false,
				"read_only":      true,
				"detected_count": len(detected),
				"detected":       detected,
			})
		}
		inst := detected[0]
		keys, _ := loadLocalKeyFlags("", "", "", nil)
		link = &localLinkState{
			Username:     inst.Username,
			AccountDir:   inst.AccountDir,
			DBStorageDir: inst.DBStorageDir,
			XWeChatDir:   inst.XWeChatDir,
			FilesRoot:    inst.FilesRoot,
			KeyInfoDB:    inst.KeyInfoDB,
			KeyInfoDat:   inst.KeyInfoDat,
			Keys:         keys,
		}
		autoDetected = true
	} else if link.Keys.Empty() {
		if keys, err := loadLocalKeyFlags("", "", "", &link.Keys); err == nil {
			link.Keys = keys
		}
	}
	insts, _ := localwechat.Discover(localwechat.DiscoverOptions{
		XWeChatDir: link.XWeChatDir,
		DataDir:    link.DBStorageDir,
		Account:    link.Username,
	})
	out := map[string]any{
		"backend":        "local",
		"profile":        localProfileName,
		"linked":         true,
		"auto_detected":  autoDetected,
		"read_only":      true,
		"username":       link.Username,
		"db_storage_dir": link.DBStorageDir,
		"xwechat_dir":    link.XWeChatDir,
		"key_configured": !link.Keys.Empty(),
	}
	if len(insts) == 1 {
		inst := insts[0]
		out["active_wal"] = inst.ActiveWAL
		out["databases_total"] = len(inst.Databases)
		out["databases_encrypted"] = inst.EncryptedCount()
	}
	return json.NewEncoder(os.Stdout).Encode(out)
}

func localContacts(ctx context.Context, baseStore Store, args []string) error {
	f := flags("contacts")
	asJSON := f.Bool("json", false, "print contacts as JSON")
	if err := parse(f, args); err != nil {
		return err
	}
	ls, link, err := requireLinkedLocal(baseStore)
	if err != nil {
		return err
	}
	snap, err := localwechat.ReadSnapshot(ctx, link.Username, link.DBStorageDir, &link.Keys, nil)
	if err != nil {
		return err
	}
	_ = saveDerivedKeyCache(ctx, ls, link)
	names := make([]string, 0, len(snap.Contacts))
	for u := range snap.Contacts {
		names = append(names, u)
	}
	sort.Strings(names)
	for _, u := range names {
		if *asJSON {
			if err := json.NewEncoder(os.Stdout).Encode(snap.Contacts[u]); err != nil {
				return err
			}
		} else {
			fmt.Println(u)
		}
	}
	return nil
}

func localHistory(ctx context.Context, baseStore Store, args []string) error {
	f := flags("history")
	limit := f.Int("limit", 50, "maximum messages to display")
	if err := parse(f, args); err != nil {
		return err
	}
	if *limit < 1 || *limit > 10000 {
		return errors.New("limit must be between 1 and 10000")
	}
	ls, link, err := requireLinkedLocal(baseStore)
	if err != nil {
		return err
	}
	snap, err := localwechat.ReadSnapshot(ctx, link.Username, link.DBStorageDir, &link.Keys, nil)
	if err != nil {
		return err
	}
	_ = saveDerivedKeyCache(ctx, ls, link)
	msgs := snap.Messages
	if len(msgs) > *limit {
		msgs = msgs[len(msgs)-*limit:]
	}
	for _, m := range msgs {
		if err := json.NewEncoder(os.Stdout).Encode(m); err != nil {
			return err
		}
	}
	return nil
}

func localRead(ctx context.Context, baseStore Store, args []string) error {
	f := flags("read")
	follow := f.Bool("follow", false, "continuously watch local WeChat db_storage for new messages")
	asJSON := f.Bool("json", false, "print decoded messages as JSON")
	if err := parse(f, args); err != nil {
		return err
	}
	ls, link, err := requireLinkedLocal(baseStore)
	if err != nil {
		return err
	}
	var lastFP localwechat.Fingerprint
	for {
		fp, err := localwechat.ComputeFingerprint(link.DBStorageDir)
		if err != nil {
			return err
		}
		if lastFP == nil || !fp.Equal(lastFP) {
			lock, err := ls.lock(ctx)
			if err != nil {
				return err
			}
			current, err := ls.link()
			if err == nil && current == nil {
				copyLink := *link
				current = &copyLink
			}
			if err == nil && current.Keys.Empty() && !link.Keys.Empty() {
				current.Keys = link.Keys
			}
			var snap localwechat.Snapshot
			if err == nil {
				snap, err = localwechat.ReadSnapshot(ctx, current.Username, current.DBStorageDir, &current.Keys, current.Cursor)
			}
			if err == nil {
				for _, m := range snap.Messages {
					if *asJSON {
						err = json.NewEncoder(os.Stdout).Encode(m)
					} else {
						_, err = fmt.Fprintf(os.Stdout, "%s %s: %s\n", time.Unix(int64(m.Timestamp), 0).Format(time.RFC3339), m.From, m.Text)
					}
					if err != nil {
						break
					}
				}
			}
			if err == nil {
				current.Cursor = snap.Cursor
				if current.LinkedAt == 0 {
					current.LinkedAt = time.Now().Unix()
				}
				err = ls.save("link.json", *current)
				link = current
			}
			lock.Close()
			if err != nil {
				return err
			}
			lastFP = fp
		}
		if !*follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func localWait(ctx context.Context, baseStore Store, args []string) error {
	f := flags("wait")
	timeout := f.Duration("timeout", 0, "maximum wait (0 waits until interrupted)")
	asJSON := f.Bool("json", false, "emit the next incoming message as JSON")
	from := f.String("from", "", "optional sender or conversation ID")
	if err := parse(f, args); err != nil {
		return err
	}
	if *timeout < 0 {
		return errors.New("timeout cannot be negative")
	}
	if *timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}
	ls, link, err := requireLinkedLocal(baseStore)
	if err != nil {
		return err
	}
	since := uint32(time.Now().Unix())
	baseline, err := localwechat.ReadSnapshot(ctx, link.Username, link.DBStorageDir, &link.Keys, nil)
	if err != nil {
		return err
	}
	_ = saveDerivedKeyCache(ctx, ls, link)
	cursor := baseline.Cursor
	seen := map[string]bool{}
	for _, m := range baseline.Messages {
		seen[m.ID] = true
	}
	lastFP, _ := localwechat.ComputeFingerprint(link.DBStorageDir)
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1 * time.Second):
		}
		fp, err := localwechat.ComputeFingerprint(link.DBStorageDir)
		if err != nil {
			return err
		}
		if fp.Equal(lastFP) {
			continue
		}
		delta, err := localwechat.ReadSnapshot(ctx, link.Username, link.DBStorageDir, &link.Keys, cursor)
		if err != nil {
			return err
		}
		lastFP = fp
		cursor = delta.Cursor
		for _, m := range delta.Messages {
			if seen[m.ID] {
				continue
			}
			seen[m.ID] = true
			if !waitMatches(m, *from, since) {
				continue
			}
			if *asJSON {
				return json.NewEncoder(os.Stdout).Encode(m)
			}
			_, err = fmt.Fprintf(os.Stdout, "%s %s: %s\n", time.Unix(int64(m.Timestamp), 0).Format(time.RFC3339), oneLine(m.From), chatSafeText(messagePreview(m)))
			return err
		}
	}
}

func saveDerivedKeyCache(ctx context.Context, ls localStore, link *localLinkState) error {
	if len(link.Keys.DerivedKeys) == 0 {
		return nil
	}
	lock, err := ls.lock(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	current, err := ls.link()
	if err != nil || current == nil {
		return err
	}
	if current.Keys.DerivedKeys == nil {
		current.Keys.DerivedKeys = map[string]string{}
	}
	changed := false
	for k, v := range link.Keys.DerivedKeys {
		if current.Keys.DerivedKeys[k] != v {
			current.Keys.DerivedKeys[k] = v
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return ls.save("link.json", *current)
}

type localChatService struct {
	mu           sync.Mutex
	store        localStore
	owner        string
	dbStorageDir string
	keys         localwechat.KeyMaterial
	cursor       map[string]int64
	lastFP       localwechat.Fingerprint
}

func (c *localChatService) sync(ctx context.Context) chatSyncResult {
	c.mu.Lock()
	defer c.mu.Unlock()
	fp, err := localwechat.ComputeFingerprint(c.dbStorageDir)
	if err != nil {
		return chatSyncResult{Err: err, Retry: true}
	}
	if c.lastFP != nil && fp.Equal(c.lastFP) {
		return chatSyncResult{}
	}
	snap, err := localwechat.ReadSnapshot(ctx, c.owner, c.dbStorageDir, &c.keys, c.cursor)
	if err != nil {
		return chatSyncResult{Err: err, Retry: true}
	}
	c.lastFP = fp
	c.cursor = snap.Cursor
	return chatSyncResult{
		Messages: snap.Messages,
		Contacts: snap.Contacts,
	}
}

func (c *localChatService) send(_ context.Context, peer, text string) chatSendResult {
	return chatSendResult{
		Peer: peer,
		Text: text,
		Err:  errors.New("Local Desktop link is read-only to avoid displacing WeChat; press Ctrl+P and use Tablet to send"),
	}
}

func localTUI(ctx context.Context, baseStore Store, args []string) error {
	f := flags("tui")
	offline := f.Bool("offline", false, "browse a single local snapshot without polling for updates")
	language := f.String("language", "en", "message translation target language")
	if err := parse(f, args); err != nil {
		return err
	}
	if !native.ValidTranslationLanguage(*language) {
		return errors.New("invalid translation language")
	}
	if !term.IsTerminal(os.Stdin.Fd()) || !term.IsTerminal(os.Stdout.Fd()) {
		return errors.New("the TUI requires a terminal; use wechat --backend local read --json or history for pipelines")
	}
	ls, link, err := requireLinkedLocal(baseStore)
	if err != nil {
		return err
	}
	snap, err := localwechat.ReadSnapshot(ctx, link.Username, link.DBStorageDir, &link.Keys, nil)
	if err != nil {
		return err
	}
	_ = saveDerivedKeyCache(ctx, ls, link)
	fp, _ := localwechat.ComputeFingerprint(link.DBStorageDir)
	service := &localChatService{
		store:        ls,
		owner:        link.Username,
		dbStorageDir: link.DBStorageDir,
		keys:         link.Keys,
		cursor:       snap.Cursor,
		lastFP:       fp,
	}
	uiCtx, cancel := context.WithCancel(ctx)
	model := newChatModel(uiCtx, service, link.Username, localProfileName, chatSnapshot{
		Messages: snap.Messages,
		Contacts: snap.Contacts,
	}, *offline)
	model.readOnly = true
	model.language = *language
	final, runErr := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion(), tea.WithReportFocus(), tea.WithContext(uiCtx)).Run()
	cancel()
	if result, ok := final.(chatModel); ok && result.nextProfile != "" {
		return &profileSwitchRequest{Profile: result.nextProfile}
	}
	if errors.Is(runErr, tea.ErrProgramKilled) && ctx.Err() != nil {
		return ctx.Err()
	}
	return runErr
}
