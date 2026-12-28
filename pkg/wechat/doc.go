// Package wechat is an unofficial client for personal WeChat accounts. It
// speaks WeChat's native protocol directly; no WeChat app is needed.
//
// [Connect] opens a connection. A new login is a QR code from
// [Session.StartLoginWithProfile] that the user approves on their phone; the
// resulting [Account] is a secret to store privately and reuse. [Session.Sync]
// then returns new messages and contacts, and methods such as
// [Session.SendText] act on the account.
//
// A Session is not safe for concurrent use. Close it after an error and
// connect again. The API may change before version 1.
package wechat
