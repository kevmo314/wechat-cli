package localwechat

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/sha512"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	sqlcipherPageSize    = 4096
	sqlcipherSaltSize    = 16
	sqlcipherIVSize      = 16
	sqlcipherHMACSize    = 64
	sqlcipherReserveSize = sqlcipherIVSize + sqlcipherHMACSize
	sqlcipherKeySize     = 32
	sqlcipherKDFRounds   = 256000
	sqlcipherHMACRounds  = 2

	walHeaderSize = 32
	walFrameHdr   = 24
	walMagicLE    = 0x377f0682
	walMagicBE    = 0x377f0683
	walFormat     = 3007000
)

// KeyMaterial holds user-supplied SQLCipher 4 key inputs and verified derived raw keys.
// It contains secret key material and must never be logged or displayed.
type KeyMaterial struct {
	Passphrase  string            `json:"passphrase,omitempty"`
	RawKeys     map[string]string `json:"raw_keys,omitempty"`
	DerivedKeys map[string]string `json:"derived_keys,omitempty"`
}

// Empty reports whether any key material has been supplied.
func (k KeyMaterial) Empty() bool {
	return strings.TrimSpace(k.Passphrase) == "" && len(k.RawKeys) == 0 && len(k.DerivedKeys) == 0
}

// LoadKeyFile reads a single passphrase or hex key from a private file.
func LoadKeyFile(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	value := strings.TrimSpace(string(data))
	if value == "" {
		return "", errors.New("key file is empty")
	}
	return value, nil
}

// LoadKeysJSONFile loads per-DB or account key mappings from JSON.
// Accepts flat maps (relpath/basename/salt -> hex key) as well as profile.keys.json style objects.
func LoadKeysJSONFile(path string) (KeyMaterial, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return KeyMaterial{}, err
	}
	var result KeyMaterial
	result.RawKeys = map[string]string{}

	var structured struct {
		AccountKey string            `json:"account_key"`
		MasterKey  string            `json:"master_key"`
		Passphrase string            `json:"passphrase"`
		RawKey     string            `json:"raw_key"`
		DBKeys     map[string]string `json:"db_keys"`
		Keys       map[string]string `json:"keys"`
		Databases  map[string]any    `json:"databases"`
	}
	if err := json.Unmarshal(data, &structured); err != nil {
		return KeyMaterial{}, fmt.Errorf("invalid keys JSON file: %w", err)
	}
	for _, candidate := range []string{structured.Passphrase, structured.AccountKey, structured.MasterKey, structured.RawKey} {
		if strings.TrimSpace(candidate) != "" && result.Passphrase == "" {
			result.Passphrase = strings.TrimSpace(candidate)
		}
	}
	addEntry := func(k, v string) {
		k = normalizeKeyLookup(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" {
			return
		}
		result.RawKeys[k] = v
	}
	for k, v := range structured.DBKeys {
		addEntry(k, v)
	}
	for k, v := range structured.Keys {
		addEntry(k, v)
	}
	for k, v := range structured.Databases {
		switch tv := v.(type) {
		case string:
			addEntry(k, tv)
		case map[string]any:
			for _, field := range []string{"raw_key", "key", "enc_key", "hex_key"} {
				if s, ok := tv[field].(string); ok && strings.TrimSpace(s) != "" {
					addEntry(k, s)
					break
				}
			}
		}
	}

	// Also accept a flat JSON map {"contact/contact.db": "<hex>", ...}
	var flat map[string]any
	if err := json.Unmarshal(data, &flat); err == nil {
		reserved := map[string]bool{
			"version": true, "account": true, "username": true, "wxid": true,
			"account_key": true, "master_key": true, "passphrase": true, "raw_key": true,
			"db_keys": true, "keys": true, "databases": true, "image_key": true, "xor_key": true,
		}
		for k, v := range flat {
			if reserved[strings.ToLower(k)] {
				continue
			}
			if s, ok := v.(string); ok {
				addEntry(k, s)
			}
		}
	}

	if len(result.RawKeys) == 0 {
		result.RawKeys = nil
	}
	if result.Empty() {
		return KeyMaterial{}, errors.New("keys JSON file contains no usable keys")
	}
	return result, nil
}

func normalizeKeyLookup(name string) string {
	name = strings.TrimSpace(filepath.ToSlash(name))
	name = strings.TrimPrefix(name, "./")
	name = strings.TrimPrefix(name, "db_storage/")
	return name
}

// ResolveDBKey finds and verifies the 32-byte SQLCipher 4 encryption key for a database page 1.
// Returns the raw 32-byte encKey (which can be cached by salt for fast subsequent opens).
func ResolveDBKey(relPath string, page1 []byte, keys *KeyMaterial) ([]byte, error) {
	if len(page1) < sqlcipherPageSize {
		return nil, errors.New("database page 1 is smaller than 4096 bytes")
	}
	salt := page1[:sqlcipherSaltSize]
	saltHex := hex.EncodeToString(salt)
	norm := normalizeKeyLookup(relPath)
	base := filepath.Base(norm)

	tryRaw := func(raw []byte) ([]byte, bool) {
		if len(raw) != sqlcipherKeySize {
			return nil, false
		}
		if verifyPage1(page1, raw) == nil {
			out := make([]byte, sqlcipherKeySize)
			copy(out, raw)
			return out, true
		}
		return nil, false
	}
	tryCandidate := func(spec string) ([]byte, bool) {
		spec = strings.TrimSpace(spec)
		if spec == "" {
			return nil, false
		}
		// Handle x'<64hex><32salt>' or x'<64hex>' syntax.
		if strings.HasPrefix(spec, "x'") && strings.HasSuffix(spec, "'") {
			spec = spec[2 : len(spec)-1]
		} else if strings.HasPrefix(spec, "X'") && strings.HasSuffix(spec, "'") {
			spec = spec[2 : len(spec)-1]
		} else if strings.HasPrefix(spec, "0x") || strings.HasPrefix(spec, "0X") {
			spec = spec[2:]
		}
		if isHexString(spec) {
			if len(spec) == 96 {
				if !strings.EqualFold(spec[64:], saltHex) {
					return nil, false
				}
				if raw, err := hex.DecodeString(spec[:64]); err == nil {
					if okKey, ok := tryRaw(raw); ok {
						return okKey, true
					}
				}
			}
			if len(spec) == 64 {
				if raw, err := hex.DecodeString(spec); err == nil {
					// 1. Try directly as a raw 32-byte SQLCipher key (instant).
					if okKey, ok := tryRaw(raw); ok {
						return okKey, true
					}
					// 2. Try raw 32 bytes as PBKDF2 passphrase.
					if derived, err := deriveSQLCipherKey(raw, salt); err == nil {
						if okKey, ok := tryRaw(derived); ok {
							return okKey, true
						}
					}
				}
			}
		}
		// 3. Try literal UTF-8/ASCII string as PBKDF2 passphrase.
		if derived, err := deriveSQLCipherKey([]byte(spec), salt); err == nil {
			if okKey, ok := tryRaw(derived); ok {
				return okKey, true
			}
		}
		return nil, false
	}

	if keys == nil || keys.Empty() {
		return nil, fmt.Errorf("database %s is encrypted (salt %s); supply --key, --key-file, --keys-file, or WECHAT_LOCAL_KEY", relPath, saltHex)
	}

	// Fast path: check cached derived keys by salt or relative path.
	if keys.DerivedKeys != nil {
		for _, lookup := range []string{saltHex, norm, base} {
			if hexKey, ok := keys.DerivedKeys[lookup]; ok {
				if raw, err := hex.DecodeString(strings.TrimSpace(hexKey)); err == nil {
					if okKey, ok := tryRaw(raw); ok {
						return okKey, nil
					}
				}
			}
		}
	}

	// Check explicit per-DB raw/passphrase entries.
	if keys.RawKeys != nil {
		for _, lookup := range []string{norm, "db_storage/" + norm, base, saltHex} {
			if spec, ok := keys.RawKeys[lookup]; ok {
				if okKey, ok := tryCandidate(spec); ok {
					cacheDerivedKey(keys, saltHex, okKey)
					return okKey, nil
				}
			}
		}
	}

	// Check account-wide passphrase / master key.
	if keys.Passphrase != "" {
		if okKey, ok := tryCandidate(keys.Passphrase); ok {
			cacheDerivedKey(keys, saltHex, okKey)
			return okKey, nil
		}
	}

	// Last resort: try all entries in RawKeys (e.g. if keyed by an arbitrary label).
	for _, spec := range keys.RawKeys {
		if okKey, ok := tryCandidate(spec); ok {
			cacheDerivedKey(keys, saltHex, okKey)
			return okKey, nil
		}
	}

	return nil, fmt.Errorf("could not decrypt %s (salt %s): key did not pass SQLCipher 4 HMAC verification", relPath, saltHex)
}

func cacheDerivedKey(keys *KeyMaterial, saltHex string, rawKey []byte) {
	if keys == nil || saltHex == "" || len(rawKey) != sqlcipherKeySize {
		return
	}
	if keys.DerivedKeys == nil {
		keys.DerivedKeys = map[string]string{}
	}
	keys.DerivedKeys[saltHex] = hex.EncodeToString(rawKey)
}

func deriveSQLCipherKey(passphrase, salt []byte) ([]byte, error) {
	return pbkdf2.Key(sha512.New, string(passphrase), salt, sqlcipherKDFRounds, sqlcipherKeySize)
}

func deriveSQLCipherHMACKey(encKey, salt []byte) ([]byte, error) {
	hmacSalt := make([]byte, len(salt))
	for i, b := range salt {
		hmacSalt[i] = b ^ 0x3a
	}
	return pbkdf2.Key(sha512.New, string(encKey), hmacSalt, sqlcipherHMACRounds, sqlcipherKeySize)
}

func verifyPage1(page1, encKey []byte) error {
	hmacKey, err := deriveSQLCipherHMACKey(encKey, page1[:sqlcipherSaltSize])
	if err != nil {
		return err
	}
	_, err = decryptSQLCipherPage(page1, 1, encKey, hmacKey)
	return err
}

func decryptSQLCipherPage(page []byte, pageNum uint32, encKey, hmacKey []byte) ([]byte, error) {
	if len(page) != sqlcipherPageSize {
		return nil, fmt.Errorf("page %d has invalid size %d", pageNum, len(page))
	}
	offset := 0
	if pageNum == 1 {
		offset = sqlcipherSaltSize
	}
	macStart := sqlcipherPageSize - sqlcipherHMACSize
	ivStart := sqlcipherPageSize - sqlcipherReserveSize

	mac := hmac.New(sha512.New, hmacKey)
	mac.Write(page[offset:macStart])
	var pgLE [4]byte
	binary.LittleEndian.PutUint32(pgLE[:], pageNum)
	mac.Write(pgLE[:])
	expected := mac.Sum(nil)
	if !hmac.Equal(expected, page[macStart:]) {
		return nil, fmt.Errorf("SQLCipher HMAC verification failed on page %d", pageNum)
	}

	block, err := aes.NewCipher(encKey)
	if err != nil {
		return nil, err
	}
	ciphertext := page[offset:ivStart]
	if len(ciphertext)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("page %d ciphertext not block-aligned", pageNum)
	}
	iv := page[ivStart:macStart]
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)

	out := make([]byte, sqlcipherPageSize)
	if pageNum == 1 {
		copy(out[:sqlcipherSaltSize], sqliteHeader)
		copy(out[sqlcipherSaltSize:ivStart], plain)
		// Sanity-check decrypted SQLite header fields (page size must match 4096).
		if binary.BigEndian.Uint16(out[16:18]) != sqlcipherPageSize {
			return nil, errors.New("decrypted page 1 does not contain a valid 4096-byte SQLite header")
		}
		// Force rollback journal mode in the standalone decrypted snapshot so SQLite
		// does not look for -wal/-shm sidecars next to the temp file.
		out[18] = 1
		out[19] = 1
	} else {
		copy(out[:ivStart], plain)
	}
	return out, nil
}

type walOverlay struct {
	pages          map[uint32][]byte
	effectivePages uint32
}

// parseWAL extracts all valid committed frames from a SQLite WAL file without locking it.
func parseWAL(path string, expectedPageSize uint32) (walOverlay, error) {
	result := walOverlay{pages: map[uint32][]byte{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) || len(data) < walHeaderSize {
		return result, nil
	}
	if err != nil {
		return result, err
	}
	magic := binary.BigEndian.Uint32(data[0:4])
	var bigEndian bool
	switch magic {
	case walMagicLE:
		bigEndian = false
	case walMagicBE:
		bigEndian = true
	default:
		return result, nil
	}
	if binary.BigEndian.Uint32(data[4:8]) != walFormat {
		return result, nil
	}
	pageSize := binary.BigEndian.Uint32(data[8:12])
	if pageSize != expectedPageSize {
		return result, nil
	}
	s0, s1 := walChecksum(data[0:24], 0, 0, bigEndian)
	if s0 != binary.BigEndian.Uint32(data[24:28]) || s1 != binary.BigEndian.Uint32(data[28:32]) {
		return result, nil
	}
	salt1 := data[16:20]
	salt2 := data[20:24]

	frameSize := walFrameHdr + int(pageSize)
	pending := map[uint32][]byte{}
	for pos := walHeaderSize; pos+frameSize <= len(data); pos += frameSize {
		hdr := data[pos : pos+walFrameHdr]
		page := data[pos+walFrameHdr : pos+frameSize]
		if !bytes.Equal(hdr[8:12], salt1) || !bytes.Equal(hdr[12:16], salt2) {
			break
		}
		ns0, ns1 := walChecksum(hdr[0:8], s0, s1, bigEndian)
		ns0, ns1 = walChecksum(page, ns0, ns1, bigEndian)
		if ns0 != binary.BigEndian.Uint32(hdr[16:20]) || ns1 != binary.BigEndian.Uint32(hdr[20:24]) {
			break
		}
		s0, s1 = ns0, ns1
		pageNum := binary.BigEndian.Uint32(hdr[0:4])
		commitSize := binary.BigEndian.Uint32(hdr[4:8])
		if pageNum == 0 {
			break
		}
		buf := make([]byte, len(page))
		copy(buf, page)
		pending[pageNum] = buf
		if commitSize > 0 {
			for p, b := range pending {
				result.pages[p] = b
			}
			result.effectivePages = commitSize
			clear(pending)
		}
	}
	return result, nil
}

func walChecksum(data []byte, s0, s1 uint32, bigEndian bool) (uint32, uint32) {
	for i := 0; i+8 <= len(data); i += 8 {
		var x0, x1 uint32
		if bigEndian {
			x0 = binary.BigEndian.Uint32(data[i : i+4])
			x1 = binary.BigEndian.Uint32(data[i+4 : i+8])
		} else {
			x0 = binary.LittleEndian.Uint32(data[i : i+4])
			x1 = binary.LittleEndian.Uint32(data[i+4 : i+8])
		}
		s0 += x0 + s1
		s1 += x1 + s0
	}
	return s0, s1
}

// SnapshotSQLite produces a standalone, decrypted, WAL-applied SQLite copy inside dstDir.
// It never locks or modifies the source database or WAL files.
func SnapshotSQLite(srcPath, relPath, dstDir string, keys *KeyMaterial) (string, error) {
	raw, err := os.ReadFile(srcPath)
	if err != nil {
		return "", err
	}
	if len(raw) < 100 {
		return "", fmt.Errorf("database %s is empty or truncated", relPath)
	}
	dstName := strings.ReplaceAll(normalizeKeyLookup(relPath), "/", "_")
	if dstName == "" {
		dstName = filepath.Base(srcPath)
	}
	dstPath := filepath.Join(dstDir, dstName)

	// Plaintext SQLite: overlay committed WAL frames directly so we don't depend on -shm.
	if bytes.Equal(raw[:len(sqliteHeader)], sqliteHeader) {
		pageSize := uint32(binary.BigEndian.Uint16(raw[16:18]))
		if pageSize == 1 {
			pageSize = 65536
		}
		if pageSize == 0 || len(raw)%int(pageSize) != 0 {
			return copyPlainSQLiteWithSidecars(srcPath, dstPath, raw)
		}
		overlay, err := parseWAL(srcPath+"-wal", pageSize)
		if err != nil {
			return "", err
		}
		basePages := uint32(len(raw) / int(pageSize))
		totalPages := basePages
		if overlay.effectivePages > 0 {
			totalPages = overlay.effectivePages
		}
		out := make([]byte, int(totalPages)*int(pageSize))
		copy(out, raw[:min(len(raw), len(out))])
		for p, frame := range overlay.pages {
			if p >= 1 && p <= totalPages {
				off := int(p-1) * int(pageSize)
				copy(out[off:off+int(pageSize)], frame)
			}
		}
		if len(out) >= 20 {
			out[18] = 1
			out[19] = 1
		}
		if err := os.WriteFile(dstPath, out, 0600); err != nil {
			return "", err
		}
		return dstPath, nil
	}

	if len(raw) < sqlcipherPageSize || len(raw)%sqlcipherPageSize != 0 {
		return "", fmt.Errorf("encrypted database %s size (%d) is not a multiple of 4096", relPath, len(raw))
	}

	overlay, err := parseWAL(srcPath+"-wal", sqlcipherPageSize)
	if err != nil {
		return "", err
	}

	page1 := raw[:sqlcipherPageSize]
	if walPage1, ok := overlay.pages[1]; ok {
		page1 = walPage1
	}
	salt := raw[:sqlcipherSaltSize]
	// Page 1 in WAL still carries the database salt in bytes 0..16, but if WAL
	// page 1 is absent we use base page 1 directly.
	if !bytes.Equal(page1[:sqlcipherSaltSize], salt) && len(overlay.pages[1]) == sqlcipherPageSize {
		// Keep salt from page 1 of the active image.
		salt = page1[:sqlcipherSaltSize]
	}

	encKey, err := ResolveDBKey(relPath, page1, keys)
	if err != nil {
		return "", err
	}
	hmacKey, err := deriveSQLCipherHMACKey(encKey, salt)
	if err != nil {
		return "", err
	}

	basePages := uint32(len(raw) / sqlcipherPageSize)
	totalPages := basePages
	if overlay.effectivePages > 0 {
		totalPages = overlay.effectivePages
	}

	f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return "", err
	}
	defer f.Close()

	for p := uint32(1); p <= totalPages; p++ {
		var encPage []byte
		if wp, ok := overlay.pages[p]; ok {
			encPage = wp
		} else if p <= basePages {
			off := int(p-1) * sqlcipherPageSize
			encPage = raw[off : off+sqlcipherPageSize]
		} else {
			return "", fmt.Errorf("missing page %d in %s WAL overlay", p, relPath)
		}
		decPage, err := decryptSQLCipherPage(encPage, p, encKey, hmacKey)
		if err != nil {
			return "", fmt.Errorf("%s: %w", relPath, err)
		}
		if _, err := f.Write(decPage); err != nil {
			return "", err
		}
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return dstPath, nil
}

func copyPlainSQLiteWithSidecars(srcPath, dstPath string, raw []byte) (string, error) {
	if err := os.WriteFile(dstPath, raw, 0600); err != nil {
		return "", err
	}
	for _, ext := range []string{"-wal", "-shm"} {
		data, err := os.ReadFile(srcPath + ext)
		if err != nil {
			continue
		}
		if err := os.WriteFile(dstPath+ext, data, 0600); err != nil {
			return "", err
		}
	}
	return dstPath, nil
}

// VerifyInstallation checks that every encrypted database in inst can be decrypted
// with keys, caching the derived 32-byte keys inside keys.DerivedKeys.
// Returns the number of verified encrypted databases and plaintext databases.
func VerifyInstallation(inst Installation, keys *KeyMaterial) (encryptedOK, plainCount int, err error) {
	for _, db := range inst.Databases {
		if !db.Encrypted {
			plainCount++
			continue
		}
		page1, readErr := readPage1ForVerify(db.Path)
		if readErr != nil {
			return encryptedOK, plainCount, fmt.Errorf("read %s: %w", db.RelPath, readErr)
		}
		if _, err = ResolveDBKey(db.RelPath, page1, keys); err != nil {
			return encryptedOK, plainCount, err
		}
		encryptedOK++
	}
	return encryptedOK, plainCount, nil
}

func readPage1ForVerify(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	buf := make([]byte, sqlcipherPageSize)
	if _, err := io.ReadFull(f, buf); err != nil {
		return nil, err
	}
	return buf, nil
}
