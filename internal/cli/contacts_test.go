package cli

import (
	"context"
	"testing"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

func TestContactsArguments(t *testing.T) {
	for _, args := range [][]string{{"nope"}, {"search"}, {"search", "--query", " "}, {"find"}, {"add", "--message", "hi"}, {"accept"},
		{"add", "--id", "a", "b"}, {"requests", "--id", "a"}, {"find", "--id", "a"}} {
		if err := contactsCommand(context.Background(), nativeStore{t.TempDir()}, args); err == nil {
			t.Errorf("accepted %q", args)
		}
	}
}

func TestSearchContacts(t *testing.T) {
	snapshot := chatSnapshot{Contacts: map[string]wechat.Contact{
		"wxid_a": {Username: "wxid_a", Nickname: "Alice", Remark: "Printing"},
		"wxid_b": {Username: "wxid_b", Nickname: "Bob"},
	}, Messages: []wechat.Message{{ID: "1", Peer: "wxid_c", Type: 1, Text: "hi"}}}
	for query, want := range map[string]string{"PRINT": "wxid_a", "bob": "wxid_b", "wxid_c": "wxid_c"} {
		if got := searchContacts(snapshot, query); len(got) != 1 || got[0].Username != want {
			t.Errorf("%s: %#v", query, got)
		}
	}
	if got := searchContacts(snapshot, "zed"); len(got) != 0 {
		t.Errorf("matched %#v", got)
	}
}

func TestContactRequests(t *testing.T) {
	message := func(id, user string, at uint32, note string) wechat.Message {
		return wechat.Message{ID: id, Type: 37, Timestamp: at, Text: `<msg fromusername="` + user + `" encryptusername="v3" fromnickname="N" alias="` + user + `_alias" content="` + note + `" ticket="v4" scene="3"/>`}
	}
	snapshot := chatSnapshot{Contacts: map[string]wechat.Contact{"wxid_a": {Username: "wxid_a", Flags: 3}, "wxid_b": {Username: "wxid_b", Flags: 2}},
		Messages: []wechat.Message{message("1", "wxid_b", 1, "old"), message("2", "wxid_a", 2, "x"), message("3", "wxid_b", 3, "new")}}
	requests := contactRequests(snapshot)
	if len(requests) != 2 || requests[0].Username != "wxid_b" || requests[0].Message != "new" || requests[0].Accepted || !requests[1].Accepted {
		t.Fatalf("requests: %#v", requests)
	}
	if r, err := findContactRequest(requests, "wxid_b_alias"); err != nil || r.Username != "wxid_b" {
		t.Errorf("by alias: %#v %v", r, err)
	}
	for _, id := range []string{"wxid_z", ""} {
		if _, err := findContactRequest(requests, id); err == nil {
			t.Errorf("found %q", id)
		}
	}
	if got := contactRequestText(snapshot.Messages[2]); got != "Contact request from N: new" {
		t.Errorf("text: %q", got)
	}
}

func TestContactToAdd(t *testing.T) {
	contacts := map[string]wechat.Contact{"friend": {Flags: 1}, "member": {Flags: 0}}
	for _, c := range []struct {
		found []wechat.FoundContact
		ok    bool
	}{{nil, false}, {[]wechat.FoundContact{{Username: "me"}}, false}, {[]wechat.FoundContact{{Username: "friend"}}, false},
		{[]wechat.FoundContact{{Username: "a"}, {Username: "b"}}, false}, {[]wechat.FoundContact{{Username: "member"}}, true}} {
		if _, err := contactToAdd(c.found, contacts, "me"); (err == nil) != c.ok {
			t.Errorf("%#v: %v", c.found, err)
		}
	}
}
