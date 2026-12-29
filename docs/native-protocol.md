# Native desktop protocol investigation

The regular desktop client uses a different protocol from ClawBot/iLink. The
ClawBot eligibility rejection does not establish that native desktop login is
unavailable for the same account.

## Independently inspected desktop build

Downloaded the official Linux amd64 package on 2026-10-22, extracted it without
installing or executing it, and inspected its executable and embedded routes:

- Package: `wechat`, version `4.1.13.26`, amd64.
- Source: <https://dldir1v6.qq.com/weixin/Universal/Linux/WeChatLinux_x86_64.deb>.
- Package SHA-256: `a0db8caeee8d1e6cfe0aa5ce58710270f8d74a90ff4920f53a3fc22aa0956fe9`.
- Executable SHA-256: `2749535f299ba67feb8ef80cab898bb0531fa8f376b16f8a72db706811c84132`.
- Executable: `opt/wechat/wechat`, stripped x86-64 ELF.

The package hash also matches the
[Flathub manifest](https://github.com/flathub/com.tencent.WeChat/blob/master/com.tencent.WeChat.yaml).
The executable hash exactly matches the reference artifact recorded by the
[agent-wechat protocol implementation](https://github.com/thisnick/agent-wechat/tree/897ad87cf569f40e53994331e654045ae1c42d4b/packages/native-client-rust/crates/wechat-protocol).
That project was inspected as a protocol reference; it is not a dependency or
backend of this Go CLI. Its reported live capabilities are not our live results.

## Native API and transport

The native client uses MMTLS record encryption with another encrypted protobuf
business envelope inside it. It has long-lived TCP and HTTP-carried shortlink
transports. The HTTP carrier can use port 80 because MMTLS itself authenticates
and encrypts its contents. These are not the JSON bot endpoints at
`ilinkai.weixin.qq.com/ilink/bot/`.

The executable contains the following routes and embedded longlink identifiers.
The business CGI identifiers come from the inspected protocol references; they
are a separate namespace from the longlink commands:

| Native route under `/cgi-bin/micromsg-bin/` | Longlink command | Business CGI | Purpose |
| --- | ---: | ---: | --- |
| `getloginqrcode` | 232 | 502 | Request normal desktop login QR |
| `checkloginqrcode` | 233 | 503 | Poll phone scan/approval |
| `secmanualauth` | 433 | 252 | Exchange phone approval for account session |
| `secautoauth` | Not independently mapped here | 763 | Renew saved authorization |
| `newinit` | 27 | 139 in older reference | Initial synchronization |
| `newsync` | 121 | 138 | Incremental synchronization |
| `newsendmsg` | 237 | 522 | Text message submission |

Some embedded configuration tables are historical. The current QR command 232
was additionally validated by a successful live request; the other mappings
have not all been exercised here. Finding an endpoint string does not by itself
validate its request schema or account behavior.

## New Go probe and live results

```sh
go run ./tools/native-probe
go run ./tools/native-probe --qr /tmp/native-login.png
```

This standalone experimental probe uses Go's cryptographic and networking
primitives. It does not invoke WeChat, Rust, OpenClaw, or a bridge service. It is
also available through `wechat login`, which now defaults to the native backend. The standalone probe itself remains account-free.

Live results on 2026-10-22:

1. Connected to `long.weixin.qq.com:80`, using the modern `0xf104` MMTLS profile.
2. Verified the pinned ECDSA server signature, encrypted handshake records,
   server Finished MAC, and authenticated application NOOP response. The server
   selected region 1 and certificate version 5.
3. Sent the desktop QR request with the `UnifiedPCLinux x86_64` device profile
   and client version `-227271398` (Linux 4.1.13.26 reference).
4. Verified the business response signature and AES-GCM authentication, and
   received a 3,852-byte PNG with native API return status zero.
5. Scanned the returned image successfully: it contains an ordinary
   `http://weixin.qq.com/x/…` native login link, not an iLink pairing link.

An initial experiment incorrectly used business CGI 502 as the longlink
command and received business status `-13`. Inspecting the executable's route
table revealed command 232. With that correction, the QR service succeeded.
This matters when implementing further native calls: the two identifiers are
not interchangeable.

The probe sends one QR request with a zero notice checksum, which this tested
service accepted. This does not establish that the same policy is accepted for
account authentication or other services. It does not poll the QR, save approval
credentials, authenticate an account, or receive/send messages. The QR image is
for protocol verification; scanning it cannot complete a login with this probe.
The socket and input sizes are bounded, and there is no insecure peer/signature
verification switch.

Unit tests cover RFC 5869 HKDF, record tampering/sequence rejection, pinned-key
signature verification, an independently generated encrypted business fixture,
and malformed structure/protobuf rejection. The native probe is account-free;
these tests are not evidence of successful account authorization.

## Existing research that can inform the next layer

[agent-wechat](https://github.com/thisnick/agent-wechat) now contains a standalone
native protocol runtime targeting this exact Linux build. Its
[supported-scope documentation](https://thisnick.github.io/agent-wechat/getting-started/native-client/)
describes operation without the official executable, primarily by taking over a
stopped existing Linux desktop profile. Fresh-profile creation remains less
established than saved-profile takeover. Its source covers native phone
approval, session renewal, sync, message crypto, and official-format storage.

This provides useful protocol evidence without making our client depend on its
Rust daemon or requiring a desktop sidecar. Our earlier local legacy Windows
probe also fetched native QR data, but it is not the modern implementation here
and does not validate current Linux account authentication.

## What this establishes about conversation history

Existing local history and native network sync are different data sources.
The referenced runtime reads preexisting history from the selected official
encrypted profile and applies subsequent native sync updates. Its documented
history support is not evidence that a fresh account session can retrieve all
old conversations from a server.

An older reference includes `syncMsg=1` in the phone-side
`extdeviceloginconfirmok` approval request. That is a lead for the login-time
recent-message option, not a tested arbitrary-history endpoint. We still need
an approved native session and controlled first-login observations to determine
what history the current desktop protocol transfers, how far back it goes, and
whether any part is transferred from the phone rather than the server.

The inspected executable contains 193 distinct `/cgi-bin/micromsg-bin/`
paths, including `extdeviceuploadlaninfo` and `bakchatcreateqrcode`. Those are
additional leads for phone/LAN login checks and backup transfer. No obvious
general-purpose history-download path appeared in that string inventory, but
string absence is not proof that such a service does not exist. History-related
protobuf names are present and do not, by themselves, identify callable APIs.

## Integrated Go CLI and approved-account result

The CLI now implements native QR request/poll, phone-grant authentication,
region redirects, encrypted account session storage, incremental sync, and text
submission. The old bot backend is selected with `--backend ilink`.

On 2026-10-23 the user scanned and approved a fresh QR. Authentication completed
and followed the server redirect to `sglong.wechat.com`. Native synchronization
returned 503 decodable messages across five archived batches, plus other native
sync commands. This demonstrates some existing-message retrieval on this
account, not a complete-history API. No message contents or authorization
material are included in this repository. Outgoing send receipts are covered
by synthetic tests; no live outgoing message has been sent.

Zero notice checksums were accepted for this account's QR polling,
authentication, and sync as well as QR retrieval. This remains an experimental
compatibility choice, rather than a claim of implementing the full official
client checksum algorithm.

The login displaced the user's other desktop session. The CLI currently uses
the Linux desktop session class; it has no tested coexistence mode. The
[reference project's published limitations](https://www.npmjs.com/package/@agent-wechat/agent-wechat)
also describe a single desktop session. A tablet protocol may be a separate
research direction, but merely changing the device label is not a validated
solution.

On 2026-12-28 an 11-day gap was used to test server retention on a tablet
session. `newsync` accepted the cursor saved before the gap with status 0, but
its earliest regular message was about 24 hours old. Rewinding only cursor key
2 (messages) gave the same result. `newinit` (longlink 27, CGI 139) with empty
cursors returned contacts and settings, but no messages. The limit therefore
appears to be server retention rather than cursor handling, and no other
history endpoint is known.

Mini program requests were tested on 2026-12-28 with a tablet session. All use
the authenticated shortlink:

| Route | CGI | Result |
| --- | ---: | --- |
| `micromsg-bin/mmwebsearch` | 719 | Search; category `262208` limits it to mini programs. JSON reply, with no base request |
| `mmbiz-bin/wxaapp/getwxausagerecord` | 1148 | Recently used usernames and times |
| `mmbiz-bin/wxaattr/wxaattrsync` | 1151 | Name, owner, version and allowed servers |
| `mmbiz-bin/wxaapp/getwxacdndownloadurl` | 1139 | Temporary address of the released `wxapkg` |
| `mmbiz-bin/js-login` | 1029 | Single-use `wx.login` code |
| `mmbiz-bin/wxaapp/customphone/getallphone` | 2536 | Numbers `getPhoneNumber` can share: the hidden form and the program's code for each |
| `mmbiz-bin/wxaattr/launchwxaapp` | 1122 | Launch; field 5 has the base library's URL, MD5 and version |
| `mmbiz-bin/wxabusiness/getruntimesession` | 3540 | Session for passing a call to the phone |

`run` gives WeChat's base library the native interface it expects: `WeixinJSCore`
(`invokeHandler`, `publishHandler`) in every frame, and `WeixinJSContext` for the
logic, which creates a second JavaScript global that shares one heap. Nested
same-origin frames provide that. Native events used are `onSubPackageReady`,
`onAppRoute`, `onAppRouteDone`, `onRequestTaskStateChange` and `onKeyboard*`.
Files are in `internal/miniprogram/web/`; tested with base library 3.17.6.

`wx.requestPayment` is passed to the phone the way the base library does on other
devices. The session above and the call go to `open.weixin.qq.com/wxaruntime/getuuid`,
`getqrcode` returns the QR code, and `lp.open.weixin.qq.com/wxaruntime/qrconnect` is
polled: 408 waiting, 404 scanned, 405 finished with the phone's answer, 403 cancelled,
402 expired. Tested up to the QR code and cancelling; no payment has been made.

Wire references: [Android message schemas](https://github.com/betteray/WeChat/tree/HEAD/WeChat/Proto/versions),
[agent-wechat](https://github.com/thisnick/agent-wechat/tree/main/packages/native-client-rust/crates/wechat-protocol), and
[Ipad860](https://github.com/o14547/Ipad860/tree/main/models/Wxapp).

Remaining gaps include reconnect handling, phone/LAN device
verification, official profile import, media transfer, and comprehensive
contact discovery. Unknown sync commands are retained privately before cursor
advancement so the current decoder does not discard them.

## Contact updates

Contact management uses authenticated shortlink requests: `/cgi-bin/micromsg-bin/getcontact` (CGI 182) fetches the current contact, and `/cgi-bin/micromsg-bin/oplog` (CGI 681) applies one `ModContact` operation (command 2). Remarks use optional field 10 (SKBuiltinString); pins use only flag mask `0x800`. The request omits unrelated optional properties and retains required identity fields from the fresh contact. Successful changes are journaled as contact updates so they survive restarts and flow through the existing projection.

The oplog response has a top-level integer status and a counted, packed list of per-operation statuses. Both must indicate success before a change is displayed as accepted. No update is automatically retried after a transport error.

Wire references: [GetContact schema](https://github.com/nsky99/wechatclient/blob/main/pkg/wechat_sdk/mmpb/pb/GetContact.proto), [ModContact schema](https://github.com/nsky99/wechatclient/blob/main/pkg/wechat_sdk/mmpb/pb/ModContact.proto), [Oplog schema](https://github.com/nsky99/wechatclient/blob/main/pkg/wechat_sdk/mmpb/pb/Oplog.proto), and the [Ipad860 remark operation](https://github.com/o14547/Ipad860/blob/main/models/Friend/SetRemarks.go). The implementation uses independently encoded protobuf fields rather than copied source code.

Live validation: authenticated self-contact lookup and an empty oplog request succeeded. The empty request submitted no contact changes. Actual remark/pin mutations and their propagation to another device remain unverified; unit tests cover targeted field selection, per-operation rejection, Unicode/empty remarks, and UI save/failure behavior.

## Device identity

Each QR login sends a 16-byte device ID in field 3 of the base request. The CLI stores one per profile in `device-PROFILE.json` at the top of the configuration directory, apart from the credentials, so logging out, an expired session, or an expired QR code does not change it. IDs from earlier versions are taken from the saved login or pending attempt. QR and encryption keys are still created for each login. `wechat login --new-device` replaces the ID.

WeChat may use other signals to recognize a device, so it can still ask for approval or report a new login.

## Finding and adding contacts

`/cgi-bin/micromsg-bin/searchcontact` (CGI 106) looks up one exact WeChat ID or phone number. Its first result is at the top level of the response, and others are in repeated field 26, whose fields are numbered differently. Someone who is not a contact is identified by a temporary username and an antispam ticket. Internal `wxid_` IDs cannot be looked up.

`/cgi-bin/micromsg-bin/verifyuser` (CGI 137) sends a contact request (operation 2, with the ticket from the lookup in field 3 of the user) or accepts one (operation 3, with the ticket from the request in field 2). An incoming request is a message of type 37 whose XML attributes hold the sender, note, scene, temporary username, and ticket.

The client handles one person per command and does not repeat a refused or failed request. Other implementations attach generated device-fingerprint data (`ExtSpamInfo`) to both operations. This client omits it and reports WeChat's refusal, if any.

Wire references: [SearchContact schema](https://github.com/nsky99/wechatclient/blob/main/pkg/wechat_sdk/mmpb/pb/SearchContact.proto), [VerifyUser schema](https://github.com/nsky99/wechatclient/blob/main/pkg/wechat_sdk/mmpb/pb/VerifyUser.proto), and the [Ipad860 contact operations](https://github.com/o14547/Ipad860/tree/main/models/Friend).

Live validation: WeChat answered a lookup with its "not found" status, and an archived incoming request was decoded. A successful lookup, sending a request, and accepting one remain unverified.

## Incoming read-state controls

Type-51 own-account messages carry cross-device controls as XML. The TUI recognizes the read component of opcodes 1, 2, and 5 only when the sender is the signed-in account, the target matches the XML username, and `lastMessage` metadata is valid. Metadata numbers may be JSON strings or integer literals; server IDs are decoded without floating-point conversion. The boundary uses the outer AddMsg timestamp, with MsgSeq distinguishing later messages in the same second. Entry/exit controls' other session behavior remains untouched.

Opcode 4's `hasreadchatlist` supplies per-conversation `lastreadtime` boundaries; its `unreadchatlist` does not mark conversations read. Unrelated control opcodes stay archived without affecting badges. Controls do not count as incoming chat activity or cause outgoing read notifications for already-covered messages.

The model tracks exact unread message IDs, persists them with drafts, and reconstructs older count-only saves. Boundaries are recovered from archived controls on startup and applied monotonically, so replay and delayed delivery do not reintroduce already-read messages or clear newer ones. Validation includes parsing archived account controls without submitting any requests, plus synthetic tests for partial clears, same-second sequence boundaries, bulk lists, account/target mismatches, malformed metadata, and restored unread state.

## File messages

`send --file` uploads through authenticated shortlink requests to `/cgi-bin/micromsg-bin/uploadappattach` (CGI 220) in ordered 50,000-byte chunks sharing one client ID, then submits a type-6 app message through `sendappmsg` (CGI 222) that references the returned media ID. An upload failure sends no message; a failure after submission is reported as uncertain and is never retried automatically.

File downloads use `/cgi-bin/micromsg-bin/downloadappattach`, whose business CGI is 221. The earlier value, 106, produced replies labelled 221 that the client rejected.

Live validation on 2026-12-25 with the tablet profile: a 118,052-byte file sent to `filehelper` downloaded byte-for-byte identical, and a file message to another account was accepted. Repeating an interrupted download of one file returned status -2; the cause is not established.

Wire reference: [Ipad860 upload](https://github.com/o14547/Ipad860/blob/main/models/Tools/UploadApp.go).

## Session renewal

An envelope status of -13 means the session expired. The client then submits the key saved at login to `/cgi-bin/micromsg-bin/secautoauth` (CGI 763) once over the shortlink, saves the replacement credentials, and repeats the original request once. The server rejects an expired session before handling its contents, so the repeat cannot duplicate a message. Renewal is not attempted unless the new credentials can be saved.

The renewal envelope also seals its seed with the first 24 bytes of the saved key, and replies may use credential 2, which carries no signature. Renewal replies omit the username, so the account is matched by UIN.

Live validation on 2026-12-25 with the tablet profile: an invalidated session renewed automatically and later calls used the saved replacement. A login from 2026-12-17 was refused with status -2023 after a newer login had been made, so how long an unused key stays valid is not established.

Wire reference: [agent-wechat](https://github.com/thisnick/agent-wechat/tree/main/packages/native-client-rust/crates/wechat-protocol).
