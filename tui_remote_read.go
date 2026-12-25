package main

import "github.com/kevmo314/wechat-cli/internal/native"

func (m *chatModel) markChatRead(peer string) {
	m.unread[peer] = 0
	delete(m.unreadIDs, peer)
}

func (m *chatModel) addUnread(message native.Message) {
	if read, ok := m.remoteReads[message.Peer]; ok && read.Covers(message) {
		return
	}
	if m.unread[message.Peer] == 0 || m.unreadIDs[message.Peer] == nil {
		m.unreadIDs[message.Peer] = map[string]bool{}
	}
	m.unreadIDs[message.Peer][message.ID] = true
	m.unread[message.Peer]++
}

// Older draft files store only counts. Reconstruct their unread set from the
// newest incoming messages once, before applying remote boundaries.
func (m *chatModel) restoreUnreadIDs() {
	for peer, count := range m.unread {
		if count <= 0 || len(m.unreadIDs[peer]) == count {
			continue
		}
		ids := map[string]bool{}
		for i := len(m.messages) - 1; i >= 0 && len(ids) < count; i-- {
			message := m.messages[i]
			if message.Peer == peer && !message.Outgoing && visibleChatMessage(message) {
				ids[message.ID] = true
			}
		}
		m.unreadIDs[peer] = ids
	}
}

func (m *chatModel) applyRemoteReads() {
	m.restoreUnreadIDs()
	for _, message := range m.messages {
		read, ok := m.remoteReads[message.Peer]
		if ok && m.unreadIDs[message.Peer][message.ID] && read.Covers(message) {
			delete(m.unreadIDs[message.Peer], message.ID)
			m.unread[message.Peer] = max(0, m.unread[message.Peer]-1)
		}
	}
}
