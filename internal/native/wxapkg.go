package native

import (
	"encoding/binary"
	"errors"
	"strings"
)

type MiniProgramFile struct {
	Name string
	Data []byte
}

// ReadMiniProgramPackage reads a wxapkg: a 14-byte header, an index of names
// with absolute offsets, then the file contents.
func ReadMiniProgramPackage(data []byte) ([]MiniProgramFile, error) {
	invalid := errors.New("unsupported or damaged mini program package")
	if len(data) < 18 || data[0] != 0xbe || data[13] != 0xed {
		return nil, invalid
	}
	end := 14 + uint64(binary.BigEndian.Uint32(data[5:]))
	if end > uint64(len(data)) || end < 18 {
		return nil, invalid
	}
	index := data[14:end]
	number := func() (uint32, bool) {
		if len(index) < 4 {
			return 0, false
		}
		value := binary.BigEndian.Uint32(index)
		index = index[4:]
		return value, true
	}
	count, _ := number()
	if uint64(count)*12 > uint64(len(index)) {
		return nil, invalid
	}
	result := make([]MiniProgramFile, 0, count)
	for range count {
		length, ok := number()
		if !ok || uint64(length) > uint64(len(index)) {
			return nil, invalid
		}
		name := strings.TrimLeft(string(index[:length]), "/")
		index = index[length:]
		offset, _ := number()
		size, ok := number()
		if !ok || name == "" || uint64(offset)+uint64(size) > uint64(len(data)) {
			return nil, invalid
		}
		result = append(result, MiniProgramFile{Name: name, Data: data[offset : uint64(offset)+uint64(size)]})
	}
	return result, nil
}
