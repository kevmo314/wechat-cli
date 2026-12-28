package wechat

import (
	"bytes"
	"crypto/elliptic"
	"crypto/rand"
	"testing"
)

func renewalFixture(uin uint32, username string) *Account {
	return &Account{Host: "long.weixin.qq.com", Profile: AndroidTabletProfile, Device: make([]byte, 16), UIN: uin, Username: username, Cookie: []byte{1}, SessionKey: make([]byte, 16), RequestKey: bytes.Repeat([]byte{1}, 24), ResponseKey: bytes.Repeat([]byte{2}, 24), AutoAuthKey: message(pb(1, buffer(make([]byte, 32))), pb(2, buffer([]byte("key"))))}
}

func TestRenewalReplyMayOmitUsername(t *testing.T) {
	private, _, _, err := elliptic.GenerateKey(elliptic.P224(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := message(pv(1, 7), pb(3, buffer(make([]byte, 16))), pb(4, buffer([]byte("new renewal key"))), pb(23, buffer(bytes.Repeat([]byte{3}, 24))), pb(24, buffer(bytes.Repeat([]byte{4}, 24))))
	reply := message(pb(1, pv(1, 0)), pv(2, 7), pb(3, auth), pb(4, pv(3, 0)))
	a := renewalFixture(7, "me")
	if _, err = decodeAccount(reply, private, a.Device, a.Host, nil); err == nil {
		t.Fatal("first login accepted a missing username")
	}
	next, err := decodeCredentials(reply, private, a.Device, a.Host, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = adoptRenewal(a, next); err != nil {
		t.Fatal(err)
	}
	if a.Username != "me" || a.Profile != AndroidTabletProfile || a.RequestKey[0] != 3 || a.ResponseKey[0] != 4 || string(a.AutoAuthKey) != "new renewal key" || !bytes.Equal(a.Cookie, []byte{1}) {
		t.Fatalf("unexpected renewed account for %q", a.Username)
	}
}

func TestRenewalRejectsAnotherAccount(t *testing.T) {
	for _, next := range []*Account{renewalFixture(8, "me"), renewalFixture(8, ""), renewalFixture(7, "other")} {
		a := renewalFixture(7, "me")
		next.RequestKey = bytes.Repeat([]byte{9}, 24)
		if adoptRenewal(a, next) == nil || a.RequestKey[0] != 1 {
			t.Fatal("adopted credentials for a different account")
		}
	}
}

func TestRenewalNeedsUsableKey(t *testing.T) {
	p, err := profileFor(AndroidTabletProfile)
	if err != nil {
		t.Fatal(err)
	}
	a := renewalFixture(7, "me")
	request, err := renewalRequest(a, p, make([]byte, 57))
	if err != nil {
		t.Fatal(err)
	}
	aes, err := getBytes(request, 2)
	if err != nil {
		t.Fatal(err)
	}
	if key, err := optionalBuffer(aes, 3); err != nil || !bytes.Equal(key, a.AutoAuthKey) {
		t.Fatal("renewal request lost its key", err)
	}
	a.AutoAuthKey = pb(1, buffer(make([]byte, 31)))
	if _, err = renewalRequest(a, p, make([]byte, 57)); err == nil {
		t.Fatal("accepted a truncated renewal key")
	}
}
