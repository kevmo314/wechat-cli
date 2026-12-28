package wechat

import (
	"context"
	"crypto/elliptic"
	"crypto/rand"
	"errors"
	"fmt"
)

// ErrSessionExpired is the server's rejection of an expired session.
var ErrSessionExpired = errors.New("native session expired (status -13); run wechat login if this persists")

func renewalRequest(a *Account, p protocolProfile, public []byte) ([]byte, error) {
	part, err := optionalBuffer(a.AutoAuthKey, 1)
	if err != nil {
		return nil, err
	}
	key, err := optionalBuffer(a.AutoAuthKey, 2)
	if err != nil {
		return nil, err
	}
	if len(part) != 32 || len(key) == 0 {
		return nil, errors.New("unsupported saved renewal key")
	}
	auth := pb(2, pb(4, buffer([]byte{0})))
	if len(a.KeyInfo) > 0 {
		auth = message(auth, pb(5, buffer(a.KeyInfo)))
	}
	device := []byte(p.deviceType)
	aes := message(pb(1, p.baseRequest(a.Device, uint64(a.UIN), 12)), pb(2, auth), pb(3, buffer(a.AutoAuthKey)), pv(6, 0), pb(9, []byte("WeChat CLI")), pb(10, device), pb(11, []byte("en")), pb(12, nil), pb(19, device))
	rsa := message(pb(2, buffer(part)), pb(3, message(pv(1, 713), pb(2, buffer(public)))))
	return message(pb(1, rsa), pb(2, aes)), nil
}

// adoptRenewal replaces only credentials, and only for the same account.
func adoptRenewal(a, next *Account) error {
	if next.Username == "" {
		next.Username = a.Username
	}
	if next.UIN != a.UIN || next.Username != a.Username {
		return errors.New("renewal returned a different account")
	}
	if len(next.AutoAuthKey) == 0 {
		next.AutoAuthKey = a.AutoAuthKey
	}
	if len(next.Cookie) == 0 {
		next.Cookie = a.Cookie
	}
	next.Profile, next.OnRenew = a.Profile, a.OnRenew
	if err := next.Validate(); err != nil {
		return err
	}
	*a = *next
	return nil
}

// Renew exchanges the renewal key saved at login for a new session without a
// QR code. It is attempted once; a rejection means a new login is required.
func (s *Session) Renew(ctx context.Context, a *Account) error {
	if err := a.Validate(); err != nil {
		return err
	}
	p, err := profileFor(a.Profile)
	if err != nil {
		return err
	}
	private, x, y, err := elliptic.GenerateKey(elliptic.P224(), rand.Reader)
	if err != nil {
		return err
	}
	defer clear(private)
	request, err := renewalRequest(a, p, elliptic.Marshal(elliptic.P224(), x, y))
	if err != nil {
		return err
	}
	response, cookie, err := s.preloginWithKey(ctx, p, 0, 763, request, a.Cookie, a.AutoAuthKey)
	if err != nil {
		return err
	}
	code, err := baseCode(response)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("server rejected renewal (status %d)", code)
	}
	next, err := decodeCredentials(response, private, a.Device, a.Host, cookie)
	if err != nil {
		return err
	}
	if err = adoptRenewal(a, next); err != nil {
		return err
	}
	if a.OnRenew != nil {
		if err = a.OnRenew(a); err != nil {
			return fmt.Errorf("renewed, but saving the new login failed: %w", err)
		}
	}
	return nil
}
