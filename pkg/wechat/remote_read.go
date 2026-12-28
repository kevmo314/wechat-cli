package wechat

import (
	"encoding/json"
	"encoding/xml"
	"io"
	"strconv"
	"strings"
)

type ReadBoundary struct {
	Peer      string
	Timestamp uint32
	Sequence  uint32
}

// Covers uses the control's AddMsg time, rather than the lastMessage metadata
// time. MsgSeq distinguishes messages arriving later in the same second.
func (r ReadBoundary) Covers(m Message) bool {
	if m.Peer != r.Peer {
		return false
	}
	if m.Timestamp != r.Timestamp {
		return m.Timestamp < r.Timestamp
	}
	return r.Sequence == 0 || m.Sequence == 0 || m.Sequence <= r.Sequence
}

func (r ReadBoundary) NewerThan(old ReadBoundary) bool {
	if r.Timestamp != old.Timestamp {
		return r.Timestamp > old.Timestamp
	}
	return old.Sequence != 0 && (r.Sequence == 0 || r.Sequence > old.Sequence)
}

// lastMessage values appear as either JSON strings or JSON integer literals.
// Decode their decimal representation without converting uint64 IDs to float64.
func validLastMessage(text string) bool {
	d := json.NewDecoder(strings.NewReader(text))
	d.UseNumber()
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return false
	}
	seen := map[string]bool{}
	for d.More() {
		key, err := d.Token()
		if err != nil {
			return false
		}
		name, ok := key.(string)
		if !ok || seen[name] || (name != "messageSvrId" && name != "MsgCreateTime") {
			return false
		}
		seen[name] = true
		value, err := d.Token()
		if err != nil {
			return false
		}
		var decimal string
		switch v := value.(type) {
		case string:
			decimal = v
		case json.Number:
			decimal = v.String()
		default:
			return false
		}
		n, err := strconv.ParseUint(decimal, 10, 64)
		if err != nil || n == 0 || strconv.FormatUint(n, 10) != decimal {
			return false
		}
	}
	end, err := d.Token()
	if err != nil || end != json.Delim('}') || len(seen) != 2 {
		return false
	}
	_, err = d.Token()
	return err == io.EOF
}

// RemoteReads recognizes only own-account read components. Entry/exit controls
// also carry other session semantics, which are intentionally left untouched.
func RemoteReads(m Message, own string) []ReadBoundary {
	if m.Type != 51 || own == "" || m.From != own || !m.Outgoing || m.Timestamp == 0 || len(m.Text) > 128*1024 {
		return nil
	}
	var doc struct {
		XMLName xml.Name
		Ops     []struct {
			ID        string   `xml:"id,attr"`
			Usernames []string `xml:"username"`
			Names     []string `xml:"name"`
			Arguments []string `xml:"arg"`
			ReadLists []struct {
				Chats []struct {
					Usernames []string `xml:"username"`
					Times     []string `xml:"lastreadtime"`
				} `xml:"chat"`
			} `xml:"hasreadchatlist"`
		} `xml:"op"`
	}
	if xml.Unmarshal([]byte(m.Text), &doc) != nil || doc.XMLName.Local != "msg" || doc.XMLName.Space != "" || len(doc.Ops) != 1 {
		return nil
	}
	op := doc.Ops[0]
	validPeer := func(peer string) bool { return peer != "" && peer != own && len(peer) <= 512 && !containsControl(peer) }
	switch op.ID {
	case "1", "2", "5":
		if !validPeer(m.To) || m.Peer != m.To || len(op.Usernames) != 1 || op.Usernames[0] != m.To || len(op.Names) != 1 || op.Names[0] != "lastMessage" || len(op.Arguments) != 1 || !validLastMessage(op.Arguments[0]) {
			return nil
		}
		if op.ID == "2" && m.To == "fmessage" {
			return nil
		}
		return []ReadBoundary{{Peer: m.To, Timestamp: m.Timestamp, Sequence: m.Sequence}}
	case "4":
		if m.To != own || m.Peer != own || len(op.ReadLists) != 1 {
			return nil
		}
		var result []ReadBoundary
		for _, chat := range op.ReadLists[0].Chats {
			if len(chat.Usernames) != 1 || !validPeer(chat.Usernames[0]) || len(chat.Times) != 1 {
				continue
			}
			timestamp, err := strconv.ParseUint(chat.Times[0], 10, 32)
			if err != nil || timestamp == 0 || timestamp > uint64(m.Timestamp) {
				continue
			}
			result = append(result, ReadBoundary{Peer: chat.Usernames[0], Timestamp: uint32(timestamp)})
		}
		return result
	}
	return nil
}
