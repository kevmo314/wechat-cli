package native

import (
	"strings"
	"testing"
)

func remoteReadFixture(op string) Message {
	return Message{ID: "control", From: "me", To: "alice", Peer: "alice", Outgoing: true, Type: 51, Timestamp: 100, Sequence: 30, Text: `<msg><op id="` + op + `"><username>alice</username><name>lastMessage</name><arg><![CDATA[{"messageSvrId":18446744073709551615,"MsgCreateTime":90}]]></arg></op></msg>`}
}

func TestRemoteReadControlsAndBoundary(t *testing.T) {
	for _, op := range []string{"1", "2", "5"} {
		m := remoteReadFixture(op)
		reads := RemoteReads(m, "me")
		if len(reads) != 1 || reads[0].Peer != "alice" || reads[0].Timestamp != 100 {
			t.Fatal("valid read control not recognized")
		}
		read := reads[0]
		for _, test := range []struct {
			message Message
			covered bool
		}{
			{Message{Peer: "alice", Timestamp: 99}, true},
			{Message{Peer: "alice", Timestamp: 100, Sequence: 29}, true},
			{Message{Peer: "alice", Timestamp: 100, Sequence: 31}, false},
			{Message{Peer: "alice", Timestamp: 101}, false},
			{Message{Peer: "bob", Timestamp: 99}, false},
		} {
			if read.Covers(test.message) != test.covered {
				t.Fatal("read boundary crossed time, sequence, or conversation")
			}
		}
	}
	for _, change := range []func(*Message){
		func(m *Message) { m.From = "bob" },
		func(m *Message) { m.To = "bob" },
		func(m *Message) { m.Outgoing = false },
		func(m *Message) { m.Type = 1 },
		func(m *Message) { m.Text = strings.ReplaceAll(m.Text, `id="1"`, `id="11"`) },
		func(m *Message) {
			m.Text = strings.Replace(m.Text, "<username>alice</username>", "<username>alice</username><username>bob</username>", 1)
		},
		func(m *Message) { m.Text = strings.Replace(m.Text, "</msg>", `<op id="1"/></msg>`, 1) },
		func(m *Message) { m.Text = strings.Replace(m.Text, "</arg>", "</arg><arg>{}</arg>", 1) },
		func(m *Message) { m.Text = "<msg>broken" },
	} {
		m := remoteReadFixture("1")
		change(&m)
		if len(RemoteReads(m, "me")) != 0 {
			t.Fatal("unsupported read control was applied")
		}
	}
}

func TestLastMessageMetadataIsLosslessAndUnambiguous(t *testing.T) {
	for _, text := range []string{`{"messageSvrId":18446744073709551615,"MsgCreateTime":90}`, `{"messageSvrId":"18446744073709551615","MsgCreateTime":"90"}`} {
		if !validLastMessage(text) {
			t.Fatal("valid uint64 boundary rejected")
		}
	}
	for _, text := range []string{`{}`, `{"messageSvrId":1.5,"MsgCreateTime":90}`, `{"messageSvrId":1,"messageSvrId":2,"MsgCreateTime":90}`, `{"messageSvrId":0,"MsgCreateTime":90}`, `{"messageSvrId":18446744073709551616,"MsgCreateTime":90}`, `{"messageSvrId":1,"MsgCreateTime":90} {}`} {
		if validLastMessage(text) {
			t.Fatal("invalid read boundary accepted")
		}
	}
}

func TestBulkReadListDoesNotClearUnreadList(t *testing.T) {
	m := Message{From: "me", To: "me", Peer: "me", Outgoing: true, Type: 51, Timestamp: 100, Text: `<msg><op id="4"><hasreadchatlist><chat><username>alice</username><lastreadtime>90</lastreadtime></chat><chat><username>zero</username><lastreadtime>0</lastreadtime></chat></hasreadchatlist><unreadchatlist><chat><username>bob</username><lastreadtime>90</lastreadtime></chat></unreadchatlist></op></msg>`}
	reads := RemoteReads(m, "me")
	if len(reads) != 1 || reads[0].Peer != "alice" || reads[0].Timestamp != 90 {
		t.Fatal("bulk read list applied incorrect boundaries")
	}
}
