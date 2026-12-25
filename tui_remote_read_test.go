package main

import (
	"fmt"
	"testing"

	"github.com/kevmo314/wechat-cli/internal/native"
)

func testRemoteRead(id string, timestamp, sequence uint32) native.Message {
	return native.Message{ID: id, From: "me", To: "bob", Peer: "bob", Outgoing: true, Type: 51, Timestamp: timestamp, Sequence: sequence, Text: `<msg><op id="1"><username>bob</username><name>lastMessage</name><arg>{"messageSvrId":"10","MsgCreateTime":"90"}</arg></op></msg>`}
}

func TestRemoteReadClearsOnlyCoveredUnreadAcrossBatches(t *testing.T) {
	m := testChatModel()
	for i, seq := range []uint32{20, 40} {
		m.addMessages([]native.Message{{ID: fmt.Sprint(10 + i), From: "bob", Peer: "bob", Type: 1, Timestamp: 100, Sequence: seq}}, true)
	}
	if m.unread["bob"] != 2 {
		t.Fatal("missing unread messages")
	}
	activity := m.activity["bob"]
	control := testRemoteRead("remote", 100, 30)
	m.addMessages([]native.Message{control}, true)
	if m.unread["bob"] != 1 || m.unreadIDs["bob"]["10"] || !m.unreadIDs["bob"]["11"] {
		t.Fatal("remote read cleared newer same-second message")
	}
	if m.activity["bob"] != activity {
		t.Fatal("read control bumped chat activity")
	}
	m.addMessages([]native.Message{control}, true)
	m.addMessages([]native.Message{testRemoteRead("older", 99, 99)}, true)
	if m.unread["bob"] != 1 {
		t.Fatal("replayed or older read changed unread")
	}
	m.addMessages([]native.Message{testRemoteRead("newer", 101, 50)}, true)
	if m.unread["bob"] != 0 {
		t.Fatal("later read did not clear remaining unread")
	}
	m.selectPeer("bob")
	if _, ok := m.readBoundary(); ok {
		t.Fatal("remote read caused an outgoing read notification")
	}
}

func TestRemoteReadBeforeMessageAndRestoredCounts(t *testing.T) {
	m := testChatModel()
	m.addMessages([]native.Message{testRemoteRead("remote", 100, 30)}, true)
	m.addMessages([]native.Message{{ID: "10", From: "bob", Peer: "bob", Type: 1, Timestamp: 99}, {ID: "11", From: "bob", Peer: "bob", Type: 1, Timestamp: 101}}, true)
	if m.unread["bob"] != 1 {
		t.Fatal("delayed delivery reintroduced an already-read message")
	}
	// Simulate a legacy drafts file that only retained its unread count.
	m.unread["bob"] = 2
	m.unreadIDs = map[string]map[string]bool{}
	m.applyRemoteReads()
	if m.unread["bob"] != 1 || !m.unreadIDs["bob"]["11"] {
		t.Fatal("archive read boundary was not applied after restoring unread state")
	}
	m.markChatRead("bob")
	if len(m.unreadIDs["bob"]) != 0 {
		t.Fatal("local read left stale unread IDs")
	}
}
