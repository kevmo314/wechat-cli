package native

import (
	"errors"
	"sort"
)

// Contact is the subset of a native ModContact needed to identify recipients.
type Contact struct {
	Members  map[string]string `json:"members,omitempty"`
	Username string            `json:"username"`
	Nickname string            `json:"nickname,omitempty"`
	Remark   string            `json:"remark,omitempty"`
	Alias    string            `json:"alias,omitempty"`
	Flags    uint32            `json:"flags,omitempty"`
	FlagMask uint32            `json:"flag_mask,omitempty"`
}

func DecodeContact(raw []byte) (Contact, error) {
	var c Contact
	sk := func(n uint64) (string, error) {
		b, err := optionalBytes(raw, n)
		if err != nil || len(b) == 0 {
			return "", err
		}
		s, err := optionalBytes(b, 1)
		return string(s), err
	}
	var err error
	c.Username, err = sk(1)
	if err != nil {
		return c, err
	}
	if c.Username == "" {
		return c, errors.New("contact has no username")
	}
	c.Nickname, err = sk(2)
	if err != nil {
		return c, err
	}
	c.Remark, err = sk(10)
	if err != nil {
		return c, err
	}
	mask, err := optionalInt(raw, 7)
	if err != nil {
		return c, err
	}
	flags, err := optionalInt(raw, 8)
	if err != nil {
		return c, err
	}
	c.FlagMask, c.Flags = uint32(mask), uint32(flags)
	alias, err := optionalBytes(raw, 30)
	c.Alias = string(alias)
	c.Members = contactRoomMembers(raw)
	return c, err
}

func (c Contact) Pinned() bool { return c.Flags&0x800 != 0 }

// EncodeContact serializes a Contact into the ModContact wire subset read by DecodeContact.
func EncodeContact(c Contact) []byte {
	var out []byte
	sk := func(field uint64, value string) {
		if value != "" {
			out = append(out, pb(field, pb(1, []byte(value)))...)
		}
	}
	sk(1, c.Username)
	sk(2, c.Nickname)
	if c.FlagMask != 0 {
		out = append(out, pv(7, uint64(c.FlagMask))...)
	}
	if c.Flags != 0 {
		out = append(out, pv(8, uint64(c.Flags))...)
	}
	sk(10, c.Remark)
	if len(c.Members) > 0 {
		users := make([]string, 0, len(c.Members))
		for u := range c.Members {
			if u != "" {
				users = append(users, u)
			}
		}
		sort.Strings(users)
		for _, u := range users {
			entry := message(pb(1, pb(1, []byte(u))), pb(2, pb(1, []byte(c.Members[u]))))
			out = append(out, pb(15, entry)...)
		}
	}
	if c.Alias != "" {
		out = append(out, pb(30, []byte(c.Alias))...)
	}
	return out
}
