package wechat

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func uploadReply(code uint64, mediaID, clientID string, total uint64) []byte {
	return message(pb(1, message(pv(1, code))), pb(3, []byte(mediaID)), pb(4, []byte(clientID)), pv(6, total))
}

func TestUploadChunksReassemble(t *testing.T) {
	data := bytes.Repeat([]byte("0123456789"), 12345)
	var got []byte
	calls := 0
	id, err := uploadChunks([]byte{8, 0}, "me", "client", "digest", data, func(request []byte) ([]byte, error) {
		calls++
		start, err := getInt(request, 7)
		if err != nil || start != uint64(len(got)) {
			t.Fatalf("start %d after %d bytes: %v", start, len(got), err)
		}
		chunk, err := optionalBuffer(request, 9)
		if err != nil {
			t.Fatal(err)
		}
		if n, _ := getInt(request, 8); n != uint64(len(chunk)) {
			t.Fatalf("declared %d, sent %d", n, len(chunk))
		}
		got = append(got, chunk...)
		media := ""
		if len(got) == len(data) {
			media = "@media"
		}
		return uploadReply(0, media, "client", uint64(len(data))), nil
	})
	if err != nil || id != "@media" || calls != 3 || !bytes.Equal(got, data) {
		t.Fatalf("id=%q calls=%d err=%v match=%v", id, calls, err, bytes.Equal(got, data))
	}
}

func TestUploadChunksStopOnBadResponse(t *testing.T) {
	data := make([]byte, uploadChunkSize+1)
	total := uint64(len(data))
	for name, reply := range map[string][]byte{
		"status":   uploadReply(5, "@media", "client", total),
		"identity": uploadReply(0, "@media", "other", total),
		"size":     uploadReply(0, "@media", "client", total+1),
	} {
		calls := 0
		if _, err := uploadChunks(nil, "me", "client", "", data, func([]byte) ([]byte, error) { calls++; return reply, nil }); err == nil || calls != 1 {
			t.Errorf("%s: err=%v calls=%d", name, err, calls)
		}
	}
	if _, err := uploadChunks(nil, "me", "client", "", data, func([]byte) ([]byte, error) { return uploadReply(0, "", "client", total), nil }); err == nil {
		t.Error("accepted a missing media ID")
	}
	want := errors.New("network")
	if _, err := uploadChunks(nil, "me", "client", "", data, func([]byte) ([]byte, error) { return nil, want }); !errors.Is(err, want) {
		t.Errorf("lost transport error: %v", err)
	}
}

func TestFileContentRoundTrip(t *testing.T) {
	name := `录用 <A&B> "final".pdf`
	content, err := fileContent(name, "@media", "abc", 42)
	if err != nil {
		t.Fatal(err)
	}
	a, ok := AttachmentFor(Message{Type: 49, Text: "<msg>" + content + "</msg>"})
	if !ok || a.Kind != "file" || a.Name != name || a.mediaID != "@media" || a.size != 42 || !strings.Contains(content, "<fileext>pdf</fileext>") {
		t.Fatalf("%+v %v %s", a, ok, content)
	}
}

func TestValidUpload(t *testing.T) {
	if err := validUpload("friend", "a.pdf", 1); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		to, name string
		size     int
	}{{"", "a", 1}, {"x\n", "a", 1}, {"x", "", 1}, {"x", "../a", 1}, {"x", "a\nb", 1}, {"x", "a", 0}, {"x", "a", MaxUploadBytes + 1}} {
		if validUpload(c.to, c.name, c.size) == nil {
			t.Errorf("accepted %+v", c)
		}
	}
}
