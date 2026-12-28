package miniprogram

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (t transport) RoundTrip(r *http.Request) (*http.Response, error) { return t(r) }

func TestPay(t *testing.T) {
	for status, want := range map[string]string{
		`window.wx_errcode=405;window.resp_data='{"data":"{\"errMsg\":\"requestPayment:ok\"}"}';`:    `{"errMsg":"requestPayment:ok"}`,
		`window.wx_errcode=405;window.resp_data='{"data":{"errMsg":"requestPayment:fail cancel"}}';`: `{"errMsg":"requestPayment:fail cancel"}`,
		`window.wx_errcode=405;window.resp_data='{"data":{}}';`:                                      "unreadable payment result; check your phone",
		`window.wx_errcode=405;window.resp_data='';`:                                                 "unreadable payment result; check your phone",
		`window.wx_errcode=403;window.resp_data='';`:                                                 "cancel",
		`window.wx_errcode=402;window.resp_data='';`:                                                 "the QR code expired",
		`<html>`: "unreadable payment status; check your phone",
	} {
		h := testHost(t)
		if _, err := h.pay(context.Background(), nil); err == nil {
			t.Fatal("paid without a phone session")
		}
		var shown string
		h.PhoneSession = func(context.Context) (string, error) { return "a b", nil }
		h.ShowPaymentQR = func(image []byte) error { shown = string(image); return nil }
		polls := 0
		h.phone.Transport = transport(func(r *http.Request) (*http.Response, error) {
			var reply string
			switch r.URL.Host + r.URL.Path {
			case "open.weixin.qq.com/wxaruntime/getuuid":
				var body struct{ Req_data string }
				var request struct{ InvokeData string }
				var call struct{ Name, Args, MiniprogramAppID string }
				_ = json.NewDecoder(r.Body).Decode(&body)
				_ = json.Unmarshal([]byte(body.Req_data), &request)
				_ = json.Unmarshal([]byte(request.InvokeData), &call)
				if r.URL.Query().Get("session_id") != "a b" || call.Name != "requestPayment" || call.Args != `{"package":"p"}` || call.MiniprogramAppID != testMiniProgram {
					t.Errorf("request %s %+v", r.URL, call)
				}
				reply = `{"uuid":"u"}`
			case "open.weixin.qq.com/wxaruntime/getqrcode":
				reply = "image"
			case "lp.open.weixin.qq.com/wxaruntime/qrconnect":
				if reply = status; polls == 0 {
					reply = `window.wx_errcode=404;window.resp_data='';`
				} else if r.URL.Query().Get("last") != "404" {
					t.Error("poll", r.URL)
				}
				polls++
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(reply))}, nil
		})
		got, err := h.pay(context.Background(), json.RawMessage(`{"package":"p"}`))
		if err != nil {
			got = []byte(err.Error())
		}
		if string(got) != want || shown != "image" {
			t.Errorf("%s: %s, shown %q", status, got, shown)
		}
	}
}
