package wechat

import (
	"encoding/binary"
	"encoding/xml"
	"strings"
	"testing"
)

func TestMiniProgramSearchDecode(t *testing.T) {
	page, err := decodeMiniProgramSearch([]byte(`{"ret":0,"continueFlag":1,"offset":5,"searchID":"77","data":[{"subBoxes":[
		{"items":[{"title":"<em class=\"highlight\">Demo</em> &amp; Co","desc":"A <em>test</em>","source":{"title":"Owner"},"jumpInfo":{"appID":"wx0123456789abcdef","userName":"gh_0123456789ab@app","appVersion":3}}]},
		{"items":[{"title":"An article","jumpInfo":{"jumpType":1}},{"title":7}]}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if !page.More || page.Offset != 5 || page.SearchID != "77" || len(page.Programs) != 1 {
		t.Fatalf("unexpected page: %+v", page)
	}
	if p := page.Programs[0]; p.Name != "Demo & Co" || p.Description != "A test" || p.Owner != "Owner" || p.Version != 3 {
		t.Fatalf("unexpected program: %+v", p)
	}
	for _, bad := range []string{`{"ret":-1}`, `not json`} {
		if _, err := decodeMiniProgramSearch([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestMiniProgramInfoDecode(t *testing.T) {
	entry := func(key, value string) []byte { return pb(3, message(pb(1, []byte(key)), pb(2, []byte(value)))) }
	response := message(entry("NickName", "Demo"), entry("UserName", "gh_0123456789ab@app"),
		entry("WxaAppInfo", `{"Appid":"wx0123456789abcdef","Network":{"RequestDomain":["https://example.test"],"UploadDomain":["https://files.example.test"],"BizDomain":["https://web.example.test"]}}`),
		entry("WxaAppVersionInfo", `{"AppVersion":9,"VersionMD5":"abc"}`))
	p, err := decodeMiniProgramInfo(response)
	if err != nil || p.AppID != "wx0123456789abcdef" || p.Version != 9 || p.PackageMD5 != "abc" || len(p.RequestDomains) != 1 || len(p.UploadDomains) != 1 || p.UploadDomains[0] != "https://files.example.test" || len(p.WebDomains) != 1 {
		t.Fatalf("unexpected info: %+v %v", p, err)
	}
	if _, err = decodeMiniProgramInfo(nil); err == nil {
		t.Fatal("accepted a reply without a program")
	}
}

func TestMiniProgramRecentAndLoginDecode(t *testing.T) {
	recent, err := decodeRecentMiniPrograms(message(pb(3, pb(1, []byte("starred"))), pb(4, message(pb(1, []byte("gh_0123456789ab@app")), pv(2, 42)))))
	if err != nil || len(recent) != 1 || recent[0].LastUsed != 42 {
		t.Fatalf("unexpected recent list: %+v %v", recent, err)
	}
	if code, err := decodeMiniProgramLogin(message(pb(2, pv(1, 0)), pb(3, []byte("synthetic")))); err != nil || code != "synthetic" {
		t.Fatalf("unexpected login: %q %v", code, err)
	}
	for _, bad := range [][]byte{message(pb(2, message(pv(1, 40013), pb(2, []byte("invalid appid"))))), message(pb(2, pv(1, 0)))} {
		if _, err := decodeMiniProgramLogin(bad); err == nil {
			t.Error("accepted a rejected login")
		}
	}
}

func TestMiniProgramPhonesDecode(t *testing.T) {
	reply := func(data string) []byte { return message(pb(2, pv(1, 0)), pb(3, []byte(data))) }
	phones, err := decodeMiniProgramPhones(reply(`{"wx_phone":{"mobile":"x","show_mobile":"138****0000","need_auth":false,"encryptedData":"e","iv":"i","cloud_id":"c","data":"{\"code\":\"k\"}"},"custom_phone_list":[{"show_mobile":"139****0000","need_auth":true}]}`))
	if err != nil || len(phones) != 2 || phones[0] != (MiniProgramPhone{Shown: "138****0000", EncryptedData: "e", IV: "i", CloudID: "c", Data: `{"code":"k"}`}) || !phones[1].NeedsCode {
		t.Fatalf("unexpected phone numbers: %+v %v", phones, err)
	}
	for _, bad := range [][]byte{message(pb(2, message(pv(1, 1400001), pb(2, []byte("no quota"))))), reply(`{}`), reply(`[`), message(pb(2, pv(1, 0)))} {
		if _, err := decodeMiniProgramPhones(bad); err == nil {
			t.Error("accepted a reply without a phone number")
		}
	}
}

func TestMiniProgramCardEscapes(t *testing.T) {
	text, err := miniProgramCard(MiniProgram{AppID: "wx0123456789abcdef", Username: "gh_0123456789ab@app", Name: "A <b> & c"}, "pages/a?x=1&y=2")
	if err != nil {
		t.Fatal(err)
	}
	var card struct {
		Title string `xml:"title"`
		Type  int    `xml:"type"`
		Path  string `xml:"weappinfo>pagepath"`
	}
	if err = xml.Unmarshal([]byte(text), &card); err != nil || card.Title != "A <b> & c" || card.Type != 33 || card.Path != "pages/a?x=1&y=2" {
		t.Fatalf("card did not round trip: %+v %v", card, err)
	}
}

func testPackage(name, body string) []byte {
	be := binary.BigEndian.AppendUint32
	size := 4 + 4 + len(name) + 8
	index := append(be(be(nil, 1), uint32(len(name))), name...)
	index = be(be(index, uint32(14+size)), uint32(len(body)))
	data := be(be(be([]byte{0xbe}, 0), uint32(size)), uint32(len(body)))
	return append(append(append(data, 0xed), index...), body...)
}

func TestMiniProgramPackage(t *testing.T) {
	data := testPackage("/app/main.js", "hello")
	files, err := ReadMiniProgramPackage(data)
	if err != nil || len(files) != 1 || string(files["app/main.js"]) != "hello" {
		t.Fatalf("unexpected files: %+v %v", files, err)
	}
	for n := range data {
		if _, err := ReadMiniProgramPackage(data[:n]); err == nil {
			t.Fatalf("accepted a package truncated to %d bytes", n)
		}
	}
	data[14] = 0xff
	if _, err := ReadMiniProgramPackage(data); err == nil {
		t.Fatal("accepted an impossible file count")
	}
}

func FuzzMiniProgramPackage(f *testing.F) {
	f.Add(testPackage("/a", "b"))
	f.Fuzz(func(t *testing.T, data []byte) { _, _ = ReadMiniProgramPackage(data) })
}

func TestMiniProgramRejectsInvalidIDs(t *testing.T) {
	var s Session
	for _, id := range []string{"", "wx123", "wx0123456789abcdef\n", "gh_0123456789ab"} {
		if _, err := s.MiniProgramInfo(t.Context(), nil, id); err == nil || !strings.Contains(err.Error(), "expected a mini program") {
			t.Errorf("accepted %q: %v", id, err)
		}
	}
}

func TestDecodeMiniProgramLibrary(t *testing.T) {
	url, sum, err := decodeMiniProgramLibrary(pb(5, message(pb(2, []byte("https://example.com/1.wxapkg")), pb(3, []byte("sum")))))
	if err != nil || url != "https://example.com/1.wxapkg" || sum != "sum" {
		t.Fatalf("%q, %q, %v", url, sum, err)
	}
	if _, _, err = decodeMiniProgramLibrary(nil); err == nil {
		t.Fatal("accepted a reply without a library")
	}
}
