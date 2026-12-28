package miniprogram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const payTimeout = 10 * time.Minute

var payStatus = regexp.MustCompile(`(?s)^\s*window\.wx_errcode=(\d+);window\.resp_data='(.*)';\s*$`)

// pay hands wx.requestPayment to the user's phone, as WeChat's own library
// does on other devices: the phone scans a QR code, shows the payment and asks
// for approval. It returns the phone's answer.
func (h *Host) pay(ctx context.Context, args json.RawMessage) (json.RawMessage, error) {
	if h.PhoneSession == nil {
		return nil, errors.New("not supported")
	}
	ctx, cancel := context.WithTimeout(ctx, payTimeout)
	defer cancel()
	session, err := h.PhoneSession(ctx)
	if err != nil {
		return nil, err
	}
	text := func(v any) string { data, _ := json.Marshal(v); return string(data) }
	data, err := h.runtime(ctx, "open", "getuuid?session_id="+url.QueryEscape(session), map[string]string{"appid": h.Program.AppID, "req_data": text(map[string]any{
		"runtimeTicket": "Test", "runtimeSessionId": session, "pathType": 1, "invokeData": text(map[string]any{
			"name": "requestPayment", "title": "发起支付", "args": string(args), "miniprogramAppID": h.Program.AppID, "isBridgedJsApi": true, "transitiveData": "", "jsapiType": "appservice",
		}),
	})})
	if err != nil {
		return nil, err
	}
	var code struct{ UUID string }
	if json.Unmarshal(data, &code) != nil || code.UUID == "" {
		return nil, errors.New("WeChat returned no payment code")
	}
	if data, err = h.runtime(ctx, "open", "getqrcode?session_id="+url.QueryEscape(session), map[string]string{"appid": h.Program.AppID, "uuid": code.UUID}); err != nil {
		return nil, err
	}
	if err = h.ShowPaymentQR(data); err != nil {
		return nil, err
	}
	last := -1
	for {
		if data, err = h.runtime(ctx, "lp.open", "qrconnect?uuid="+url.QueryEscape(code.UUID)+"&last="+strconv.Itoa(last), nil); err != nil {
			return nil, err
		}
		reply := payStatus.FindSubmatch(data)
		if reply == nil {
			return nil, errors.New("unreadable payment status; check your phone")
		}
		switch last, _ = strconv.Atoi(string(reply[1])); last {
		case 404, 408: // scanned, or still waiting
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Second):
			}
		case 405:
			return payResult(reply[2])
		case 403:
			return nil, errors.New("cancel")
		case 402:
			return nil, errors.New("the QR code expired")
		default:
			return nil, fmt.Errorf("payment status %d; check your phone", last)
		}
	}
}

// payResult reads the phone's answer, which may itself be JSON in a string.
func payResult(data []byte) (json.RawMessage, error) {
	var reply struct{ Data json.RawMessage }
	var inner string
	err := json.Unmarshal(data, &reply)
	if err == nil && json.Unmarshal(reply.Data, &inner) == nil {
		reply.Data = json.RawMessage(inner)
	}
	var result struct{ ErrMsg string }
	if err != nil || json.Unmarshal(reply.Data, &result) != nil || !strings.HasPrefix(result.ErrMsg, "requestPayment:") {
		return nil, errors.New("unreadable payment result; check your phone")
	}
	return reply.Data, nil
}

// runtime calls the WeChat service that passes calls to a phone.
func (h *Host) runtime(ctx context.Context, host, path string, body any) ([]byte, error) {
	method, data := http.MethodGet, []byte(nil)
	if body != nil {
		method = http.MethodPost
		data, _ = json.Marshal(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, "https://"+host+".weixin.qq.com/wxaruntime/"+path, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := h.phone.Do(request)
	if err != nil {
		return nil, errors.New("could not reach WeChat's payment service")
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("WeChat's payment service returned HTTP %d", response.StatusCode)
	}
	return io.ReadAll(io.LimitReader(response.Body, 4*1024*1024))
}
