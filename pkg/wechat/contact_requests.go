package wechat

import (
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Operations of the verifyuser request.
const (
	verifyRequest = 2
	verifyAccept  = 3
)

// How a contact was found. WeChat shows it to the person being added.
const (
	sceneWeChatID = 3
	scenePhone    = 15
)

var phoneNumber = regexp.MustCompile(`^\+?[0-9][0-9 ()-]{4,}$`)

// FoundContact is the public profile of a user found with FindContacts.
type FoundContact struct {
	// Username is a temporary ID unless the user is already a contact.
	Username  string `json:"username"`
	Nickname  string `json:"nickname,omitempty"`
	Alias     string `json:"alias,omitempty"`
	Sex       uint32 `json:"sex,omitempty"`
	Country   string `json:"country,omitempty"`
	Province  string `json:"province,omitempty"`
	City      string `json:"city,omitempty"`
	Signature string `json:"signature,omitempty"`
	ticket    string
	scene     uint64
}

// ContactRequest is a request from someone who wants to be a contact.
type ContactRequest struct {
	Username  string `json:"username"`
	Nickname  string `json:"nickname,omitempty"`
	Alias     string `json:"alias,omitempty"`
	Message   string `json:"message,omitempty"`
	Timestamp uint32 `json:"timestamp"`
	stranger  string
	ticket    string
	scene     uint64
}

func nestedString(data []byte, number uint64) (string, error) {
	b, err := optionalBytes(data, number)
	if err != nil || len(b) == 0 {
		return "", err
	}
	s, err := optionalBytes(b, 1)
	return string(s), err
}

// contactStatus is requireSuccess with WeChat's own explanation, which
// distinguishes an unknown user from a restricted account.
func contactStatus(response []byte) error {
	code, err := baseCode(response)
	if err != nil || code == 0 {
		return err
	}
	base, err := getBytes(response, 1)
	if err != nil {
		return err
	}
	text, _ := nestedString(base, 2)
	if content := elementText(text, "Content"); content != "" {
		text = content
	}
	if text = plainText(text); text != "" {
		return fmt.Errorf("WeChat refused: %s (status %d)", text, code)
	}
	return fmt.Errorf("WeChat refused (status %d)", code)
}

func elementText(text, name string) string {
	d := xml.NewDecoder(strings.NewReader(text))
	for {
		token, err := d.Token()
		if err != nil {
			return ""
		}
		if start, ok := token.(xml.StartElement); ok && start.Name.Local == name {
			var value string
			if d.DecodeElement(&value, &start) != nil {
				return ""
			}
			return value
		}
	}
}

// FindContacts looks up users by exact WeChat ID or phone number. WeChat
// restricts accounts that make many lookups.
func (s *Session) FindContacts(ctx context.Context, a *Account, id string) ([]FoundContact, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	id = strings.TrimSpace(id)
	scene := uint64(sceneWeChatID)
	if phoneNumber.MatchString(id) {
		id = strings.NewReplacer(" ", "", "(", "", ")", "", "-", "").Replace(id)
		scene = scenePhone
	}
	if id == "" || len(id) > 64 || strings.ContainsAny(id, " \t\r\n") {
		return nil, errors.New("use an exact WeChat ID or phone number")
	}
	p, _ := profileFor(a.Profile)
	response, err := s.authenticated(ctx, a, 0, 106, message(pb(1, p.baseRequest(a.Device, uint64(a.UIN), 0)),
		pb(2, pb(1, []byte(id))), pv(5, 1), pv(6, 1)))
	if err != nil {
		return nil, err
	}
	return decodeFoundContacts(response, scene)
}

func decodeFoundContacts(response []byte, scene uint64) ([]FoundContact, error) {
	if err := contactStatus(response); err != nil {
		return nil, err
	}
	// The first result is at the top level, and others are in a list whose
	// fields are numbered differently.
	first, err := decodeFoundContact(response, 6, 8, 9, 10, 15, 22, 30)
	if err != nil {
		return nil, err
	}
	found := []FoundContact{}
	seen := map[string]bool{"": true}
	add := func(c FoundContact) {
		if !seen[c.Username] {
			seen[c.Username] = true
			c.scene = scene
			found = append(found, c)
		}
	}
	add(first)
	fs, err := fields(response)
	if err != nil {
		return nil, err
	}
	for _, f := range fs {
		if f.number != 26 || f.wire != 2 {
			continue
		}
		item, err := decodeFoundContact(f.data, 5, 7, 8, 9, 14, 21, 26)
		if err != nil {
			return nil, err
		}
		add(item)
	}
	return found, nil
}

func decodeFoundContact(raw []byte, sex, province, city, signature, alias, country, ticket uint64) (FoundContact, error) {
	var c FoundContact
	var err error
	// Both layouts begin with the names, after the top level's base response.
	first := uint64(1)
	if sex == 6 {
		first = 2
	}
	if c.Username, err = nestedString(raw, first); err != nil {
		return c, err
	}
	if c.Nickname, err = nestedString(raw, first+1); err != nil {
		return c, err
	}
	value, err := optionalInt(raw, sex)
	if err != nil {
		return c, err
	}
	c.Sex = uint32(value)
	for _, field := range []struct {
		number uint64
		value  *string
	}{{province, &c.Province}, {city, &c.City}, {signature, &c.Signature}, {alias, &c.Alias}, {country, &c.Country}, {ticket, &c.ticket}} {
		b, err := optionalBytes(raw, field.number)
		if err != nil {
			return c, err
		}
		*field.value = string(b)
	}
	return c, nil
}

// RequestContact asks a user found with FindContacts to become a contact.
// Do not repeat it after an error, because WeChat may have delivered it.
func (s *Session) RequestContact(ctx context.Context, a *Account, contact FoundContact, text string) error {
	if contact.Username == "" || contact.ticket == "" {
		return errors.New("WeChat did not allow a request to this user")
	}
	if !utf8.ValidString(text) || utf8.RuneCountInString(text) > 50 {
		return errors.New("the message can have at most 50 characters")
	}
	return s.verifyUser(ctx, a, verifyRequest, contact.scene, text, pb(1, []byte(contact.Username)), pb(2, nil), pb(3, []byte(contact.ticket)))
}

// AcceptContact accepts a request decoded by ContactRequestFrom.
func (s *Session) AcceptContact(ctx context.Context, a *Account, request ContactRequest) error {
	if request.stranger == "" || request.ticket == "" {
		return errors.New("this request cannot be accepted")
	}
	return s.verifyUser(ctx, a, verifyAccept, request.scene, "", pb(1, []byte(request.stranger)), pb(2, []byte(request.ticket)), pb(3, nil))
}

func (s *Session) verifyUser(ctx context.Context, a *Account, operation, scene uint64, text string, user ...[]byte) error {
	if err := a.Validate(); err != nil {
		return err
	}
	p, _ := profileFor(a.Profile)
	response, err := s.authenticated(ctx, a, 0, 137, message(pb(1, p.baseRequest(a.Device, uint64(a.UIN), 0)),
		verifyUserFields(operation, scene, text, user...)))
	if err != nil {
		return err
	}
	return decodeVerifyUser(response)
}

func verifyUserFields(operation, scene uint64, text string, user ...[]byte) []byte {
	return message(pv(2, operation), pv(3, 1), pb(4, message(user...)), pb(5, []byte(text)),
		pv(6, 1), pb(7, binary.AppendUvarint(nil, scene)), pv(12, 1))
}

func decodeVerifyUser(response []byte) error {
	if err := contactStatus(response); err != nil {
		return err
	}
	spam, err := optionalBytes(response, 4)
	if err != nil || len(spam) == 0 {
		return err
	}
	blocked, err := optionalInt(spam, 1)
	if err != nil || blocked == 0 {
		return err
	}
	title, _ := optionalBytes(spam, 2)
	detail, _ := optionalBytes(spam, 3)
	return fmt.Errorf("WeChat blocked this: %s", strings.TrimSpace(plainText(string(title))+" "+plainText(string(detail))))
}

// ContactRequestFrom reads an incoming contact request, a message of type 37.
func ContactRequestFrom(m Message) (ContactRequest, bool) {
	if m.Type != 37 || m.Outgoing {
		return ContactRequest{}, false
	}
	var body struct {
		XMLName  xml.Name `xml:"msg"`
		Username string   `xml:"fromusername,attr"`
		Stranger string   `xml:"encryptusername,attr"`
		Nickname string   `xml:"fromnickname,attr"`
		Alias    string   `xml:"alias,attr"`
		Content  string   `xml:"content,attr"`
		Ticket   string   `xml:"ticket,attr"`
		Scene    uint32   `xml:"scene,attr"`
	}
	if err := xml.NewDecoder(io.LimitReader(strings.NewReader(m.Text), 128*1024)).Decode(&body); err != nil || body.Username == "" {
		return ContactRequest{}, false
	}
	return ContactRequest{Username: body.Username, Nickname: body.Nickname, Alias: body.Alias, Message: body.Content,
		Timestamp: m.Timestamp, stranger: body.Stranger, ticket: body.Ticket, scene: uint64(body.Scene)}, true
}
