package wechat

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
)

func contactReply(code uint64, text string, rest ...[]byte) []byte {
	return message(append([][]byte{pb(1, message(pv(1, code), pb(2, pb(1, []byte(text)))))}, rest...)...)
}

func TestDecodeFoundContacts(t *testing.T) {
	name := func(field uint64, value string) []byte { return pb(field, pb(1, []byte(value))) }
	item := func(id string) []byte {
		return pb(26, message(name(1, id), name(2, "Bob"), pv(5, 1), pb(8, []byte("Shenzhen")), pb(14, []byte("bob")), pb(26, []byte("t2"))))
	}
	found, err := decodeFoundContacts(contactReply(0, "", name(2, "v3_a@stranger"), name(3, "Alice"), pv(6, 2), pb(8, []byte("Guangdong")),
		pb(10, []byte("hi")), pb(15, []byte("alice")), pb(22, []byte("CN")), item("v3_a@stranger"), item("v3_b@stranger"), pb(30, []byte("t1"))), scenePhone)
	if err != nil || len(found) != 2 {
		t.Fatalf("found: %#v %v", found, err)
	}
	if want := (FoundContact{Username: "v3_a@stranger", Nickname: "Alice", Alias: "alice", Sex: 2, Country: "CN", Province: "Guangdong", Signature: "hi", ticket: "t1", scene: 15}); found[0] != want {
		t.Errorf("first: %#v", found[0])
	}
	if want := (FoundContact{Username: "v3_b@stranger", Nickname: "Bob", Alias: "bob", Sex: 1, City: "Shenzhen", ticket: "t2", scene: 15}); found[1] != want {
		t.Errorf("second: %#v", found[1])
	}
	refused := contactReply(uint64(0xfffffffffffffffc), "<e><ShowType>1</ShowType><Content><![CDATA[User not found]]></Content></e>")
	if _, err = decodeFoundContacts(refused, 3); err == nil || !strings.Contains(err.Error(), "User not found (status -4)") {
		t.Errorf("refusal: %v", err)
	}
}

func TestVerifyUser(t *testing.T) {
	// Independent fixture: send, one user (v1, empty ticket, v2), text hi, scene 3.
	got := verifyUserFields(verifyRequest, sceneWeChatID, "hi", pb(1, []byte("v1")), pb(2, nil), pb(3, []byte("v2")))
	want, _ := hex.DecodeString("10021801220a0a02763112001a0276322a02686930013a01036001")
	if !bytes.Equal(got, want) {
		t.Errorf("request: %x, want %x", got, want)
	}
	if err := decodeVerifyUser(contactReply(0, "", pb(4, pv(1, 0)))); err != nil {
		t.Errorf("accepted: %v", err)
	}
	if err := decodeVerifyUser(contactReply(0, "", pb(4, message(pv(1, 1), pb(2, []byte("Too many requests")))))); err == nil || !strings.Contains(err.Error(), "Too many requests") {
		t.Errorf("blocked: %v", err)
	}
}

func TestContactRequestFrom(t *testing.T) {
	m := Message{Type: 37, Timestamp: 9, Text: `<msg fromusername="wxid_a" encryptusername="v3_a@stranger" fromnickname="A &amp; B" content="Hello" scene="30" alias="ab" ticket="v4_t@stranger" opcode="2"><brandlist count="0"></brandlist></msg>`}
	r, ok := ContactRequestFrom(m)
	if want := (ContactRequest{Username: "wxid_a", Nickname: "A & B", Alias: "ab", Message: "Hello", Timestamp: 9, stranger: "v3_a@stranger", ticket: "v4_t@stranger", scene: 30}); !ok || r != want {
		t.Fatalf("request: %#v %v", r, ok)
	}
	for _, bad := range []Message{{Type: 1, Text: m.Text}, {Type: 37, Text: "<msg/>"}, {Type: 37, Text: "text"}, {Type: 37, Text: m.Text, Outgoing: true}} {
		if _, ok := ContactRequestFrom(bad); ok {
			t.Errorf("read %#v", bad)
		}
	}
}
