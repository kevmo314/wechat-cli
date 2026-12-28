package wechat

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"regexp"
	"strings"
)

// Search result category for mini programs, and the scene of WeChat's own
// mini program list.
const (
	miniProgramCategory = 262208
	miniProgramScene    = 1001
)

var (
	miniProgramAppID    = regexp.MustCompile(`^wx[0-9a-f]{16}$`)
	miniProgramUsername = regexp.MustCompile(`^gh_[0-9a-f]{12}@app$`)
	markupTag           = regexp.MustCompile(`<[^>]*>`)
)

func IsMiniProgramAppID(id string) bool { return miniProgramAppID.MatchString(id) }

type MiniProgram struct {
	AppID       string `json:"app_id,omitempty"`
	Username    string `json:"username"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Owner       string `json:"owner,omitempty"`
	Icon        string `json:"icon,omitempty"`
	Version     uint32 `json:"version,omitempty"`
	PackageMD5  string `json:"package_md5,omitempty"`
	// RequestDomains are the servers the program may call.
	RequestDomains []string `json:"request_domains,omitempty"`
	// UploadDomains are the servers it may send files to.
	UploadDomains []string `json:"upload_domains,omitempty"`
	// WebDomains are the sites it may show in a <web-view>.
	WebDomains []string `json:"web_domains,omitempty"`
	LastUsed   uint32   `json:"last_used,omitempty"`
}
type MiniProgramPage struct {
	Programs []MiniProgram
	SearchID string
	Offset   uint32
	More     bool
}

func plainText(value string) string {
	return strings.Join(strings.Fields(html.UnescapeString(markupTag.ReplaceAllString(value, ""))), " ")
}

func (s *Session) miniProgramRequest(ctx context.Context, a *Account, cgi uint64, fields ...[]byte) ([]byte, error) {
	if err := a.Validate(); err != nil {
		return nil, err
	}
	p, _ := profileFor(a.Profile)
	base := pb(1, p.baseRequest(a.Device, uint64(a.UIN), 0))
	response, err := s.authenticated(ctx, a, 0, cgi, message(append([][]byte{base}, fields...)...))
	if err != nil {
		return nil, err
	}
	return response, requireSuccess(response)
}

// SearchMiniPrograms returns one page. Pass the previous page to continue it.
func (s *Session) SearchMiniPrograms(ctx context.Context, a *Account, query string, previous MiniProgramPage) (MiniProgramPage, error) {
	if err := a.Validate(); err != nil {
		return MiniProgramPage{}, err
	}
	if strings.TrimSpace(query) == "" || len(query) > 512 {
		return MiniProgramPage{}, errors.New("search text must be between 1 and 512 bytes")
	}
	p, _ := profileFor(a.Profile)
	// Unlike the others, this request has no base request.
	request := message(pv(1, 0), pb(2, []byte(query)), pv(3, uint64(previous.Offset)), pv(4, miniProgramCategory),
		pv(5, uint64(uint32(p.version))), pv(8, 3), pb(9, []byte(previous.SearchID)), pv(10, 1), pb(19, []byte("zh_CN")))
	response, err := s.authenticated(ctx, a, 0, 719, request)
	if err != nil {
		return MiniProgramPage{}, err
	}
	if err = requireSuccess(response); err != nil {
		return MiniProgramPage{}, err
	}
	data, err := optionalBytes(response, 4)
	if err != nil {
		return MiniProgramPage{}, err
	}
	return decodeMiniProgramSearch(data)
}

func decodeMiniProgramSearch(data []byte) (MiniProgramPage, error) {
	var result MiniProgramPage
	var reply struct {
		Code     int    `json:"ret"`
		More     int    `json:"continueFlag"`
		Offset   uint32 `json:"offset"`
		SearchID string `json:"searchID"`
		Data     []struct {
			Boxes []struct {
				Items []json.RawMessage `json:"items"`
			} `json:"subBoxes"`
			Items []json.RawMessage `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &reply); err != nil {
		return result, errors.New("unreadable mini program search reply")
	}
	if reply.Code != 0 {
		return result, fmt.Errorf("mini program search status %d", reply.Code)
	}
	result.More, result.Offset, result.SearchID = reply.More != 0, reply.Offset, reply.SearchID
	add := func(items []json.RawMessage) {
		for _, raw := range items {
			var item struct {
				Title       string `json:"title"`
				Description string `json:"desc"`
				Icon        string `json:"iconUrl"`
				Jump        struct {
					AppID    string `json:"appID"`
					Username string `json:"userName"`
					Version  uint32 `json:"appVersion"`
				} `json:"jumpInfo"`
				Source struct {
					Title string `json:"title"`
				} `json:"source"`
			}
			// Results can include other kinds of cards.
			if json.Unmarshal(raw, &item) != nil || !miniProgramAppID.MatchString(item.Jump.AppID) {
				continue
			}
			result.Programs = append(result.Programs, MiniProgram{AppID: item.Jump.AppID, Username: item.Jump.Username,
				Name: plainText(item.Title), Description: plainText(item.Description), Owner: plainText(item.Source.Title), Icon: item.Icon, Version: item.Jump.Version})
		}
	}
	for _, group := range reply.Data {
		add(group.Items)
		for _, box := range group.Boxes {
			add(box.Items)
		}
	}
	return result, nil
}

// RecentMiniPrograms lists recently used programs, newest first. WeChat
// returns only their usernames; use MiniProgramInfo for the rest.
func (s *Session) RecentMiniPrograms(ctx context.Context, a *Account) ([]MiniProgram, error) {
	response, err := s.miniProgramRequest(ctx, a, 1148, pv(2, 6), pv(3, 3), pv(4, 0x7fffffff), pv(5, 32))
	if err != nil {
		return nil, err
	}
	return decodeRecentMiniPrograms(response)
}

func decodeRecentMiniPrograms(response []byte) ([]MiniProgram, error) {
	fs, err := fields(response)
	if err != nil {
		return nil, err
	}
	var result []MiniProgram
	for _, f := range fs {
		if f.number != 4 || f.wire != 2 {
			continue
		}
		username, err := getBytes(f.data, 1)
		if err != nil {
			return nil, err
		}
		used, err := optionalInt(f.data, 2)
		if err != nil {
			return nil, err
		}
		result = append(result, MiniProgram{Username: string(username), LastUsed: uint32(used)})
	}
	return result, nil
}

// MiniProgramInfo looks up a program by AppID or gh_…@app username.
func (s *Session) MiniProgramInfo(ctx context.Context, a *Account, id string) (MiniProgram, error) {
	var key []byte
	switch {
	case miniProgramAppID.MatchString(id):
		key = pb(4, []byte(id))
	case miniProgramUsername.MatchString(id):
		key = pb(2, []byte(id))
	default:
		return MiniProgram{}, errors.New("expected a mini program AppID (wx…) or username (gh_…@app)")
	}
	response, err := s.miniProgramRequest(ctx, a, 1151, key, pb(3, nil), pb(7, message(pv(1, miniProgramScene), pv(2, 0))))
	if err != nil {
		return MiniProgram{}, err
	}
	result, err := decodeMiniProgramInfo(response)
	if err == nil && id != result.AppID && id != result.Username {
		err = errors.New("mini program was not found")
	}
	return result, err
}

func decodeMiniProgramInfo(response []byte) (MiniProgram, error) {
	var result MiniProgram
	fs, err := fields(response)
	if err != nil {
		return result, err
	}
	for _, f := range fs {
		if f.number != 3 || f.wire != 2 {
			continue
		}
		key, err := optionalBytes(f.data, 1)
		if err != nil {
			return result, err
		}
		value, err := optionalBytes(f.data, 2)
		if err != nil {
			return result, err
		}
		switch string(key) {
		case "NickName":
			result.Name = string(value)
		case "UserName":
			result.Username = string(value)
		case "Signature":
			result.Description = string(value)
		case "BrandIconURL":
			result.Icon = string(value)
		case "RegisterSource":
			var source struct{ RegisterBody string }
			_ = json.Unmarshal(value, &source)
			result.Owner = source.RegisterBody
		case "WxaAppInfo":
			var info struct {
				Appid   string
				Network struct{ RequestDomain, UploadDomain, BizDomain []string }
			}
			if json.Unmarshal(value, &info) != nil {
				return result, errors.New("unreadable mini program information")
			}
			result.AppID, result.RequestDomains = info.Appid, info.Network.RequestDomain
			result.UploadDomains, result.WebDomains = info.Network.UploadDomain, info.Network.BizDomain
		case "WxaAppVersionInfo":
			var version struct {
				AppVersion uint32
				VersionMD5 string
			}
			if json.Unmarshal(value, &version) != nil {
				return result, errors.New("unreadable mini program version")
			}
			result.Version, result.PackageMD5 = version.AppVersion, version.VersionMD5
		}
	}
	if !miniProgramAppID.MatchString(result.AppID) || !miniProgramUsername.MatchString(result.Username) {
		return result, errors.New("mini program was not found")
	}
	return result, nil
}

// MiniProgramLogin returns the short-lived, single-use code that wx.login
// gives a program. Whoever redeems it with the program's own server is signed
// in there as this account.
func (s *Session) MiniProgramLogin(ctx context.Context, a *Account, appID string) (string, error) {
	if !miniProgramAppID.MatchString(appID) {
		return "", errors.New("expected a mini program AppID (wx…)")
	}
	response, err := s.miniProgramRequest(ctx, a, 1029, pb(2, []byte(appID)), pv(4, 1), pv(7, 0), pb(8, message(pv(2, miniProgramScene), pv(3, 1))))
	if err != nil {
		return "", err
	}
	return decodeMiniProgramLogin(response)
}

func requireMiniProgramSuccess(response []byte, name string) error {
	status, err := optionalBytes(response, 2)
	if err != nil {
		return err
	}
	code, err := optionalInt(status, 1)
	if err != nil {
		return err
	}
	if int32(code) != 0 {
		text, _ := optionalBytes(status, 2)
		return fmt.Errorf("mini program %s status %d: %q", name, int32(code), text)
	}
	return nil
}

func decodeMiniProgramLogin(response []byte) (string, error) {
	if err := requireMiniProgramSuccess(response, "login"); err != nil {
		return "", err
	}
	login, err := optionalBytes(response, 3)
	if err == nil && len(login) == 0 {
		err = errors.New("mini program login returned no code; open it on your phone first")
	}
	return string(login), err
}

// MiniProgramPhone is a phone number the user can share with one program. Shown
// has its middle digits hidden; the other fields let the program's own server
// read the whole number.
type MiniProgramPhone struct {
	Shown         string `json:"show_mobile"`
	EncryptedData string `json:"encryptedData"`
	IV            string `json:"iv"`
	CloudID       string `json:"cloud_id"`
	Data          string `json:"data"`
	// NeedsCode means WeChat wants a text message code first.
	NeedsCode bool `json:"need_auth"`
}

// MiniProgramPhones lists the account's own number, then any others the user
// has saved for mini programs.
func (s *Session) MiniProgramPhones(ctx context.Context, a *Account, appID string) ([]MiniProgramPhone, error) {
	if !miniProgramAppID.MatchString(appID) {
		return nil, errors.New("expected a mini program AppID (wx…)")
	}
	response, err := s.miniProgramRequest(ctx, a, 2536, pb(2, []byte(appID)), pb(3, []byte(`{"api_name":"webapi_getuserwxphone","with_credentials":true}`)))
	if err != nil {
		return nil, err
	}
	return decodeMiniProgramPhones(response)
}

func decodeMiniProgramPhones(response []byte) ([]MiniProgramPhone, error) {
	if err := requireMiniProgramSuccess(response, "phone number"); err != nil {
		return nil, err
	}
	data, err := optionalBytes(response, 3)
	if err != nil {
		return nil, err
	}
	var reply struct {
		Own   MiniProgramPhone   `json:"wx_phone"`
		Saved []MiniProgramPhone `json:"custom_phone_list"`
	}
	if err = json.Unmarshal(data, &reply); err != nil {
		return nil, errors.New("invalid phone number reply")
	}
	var phones []MiniProgramPhone
	for _, phone := range append([]MiniProgramPhone{reply.Own}, reply.Saved...) {
		if phone.Shown != "" {
			phones = append(phones, phone)
		}
	}
	if len(phones) == 0 {
		return nil, errors.New("WeChat returned no phone number; link one to your account on your phone")
	}
	return phones, nil
}

// MiniProgramPhoneSession starts a session through which a program running here
// can ask the user's phone to do something, such as approve a payment.
func (s *Session) MiniProgramPhoneSession(ctx context.Context, a *Account, appID string) (string, error) {
	if !miniProgramAppID.MatchString(appID) {
		return "", errors.New("expected a mini program AppID (wx…)")
	}
	response, err := s.miniProgramRequest(ctx, a, 3540, pb(2, []byte(appID)), pv(3, 0))
	if err != nil {
		return "", err
	}
	id, err := optionalBytes(response, 2)
	if err == nil && len(id) == 0 {
		err = errors.New("WeChat returned no phone session")
	}
	return string(id), err
}

// MiniProgramPackageURL returns a temporary address for the whole package.
func (s *Session) MiniProgramPackageURL(ctx context.Context, a *Account, program MiniProgram) (string, error) {
	if program.Version == 0 || program.PackageMD5 == "" {
		return "", errors.New("mini program has no released package")
	}
	source := message(pv(1, miniProgramScene), pv(2, 0), pv(3, 1), pv(4, 0))
	response, err := s.miniProgramRequest(ctx, a, 1139, pv(2, 0), pb(3, []byte(program.AppID)), pv(4, uint64(program.Version)),
		pb(5, []byte(program.PackageMD5)), pv(6, 0), pv(7, 0), pv(9, 0), pv(18, miniProgramScene), pb(19, source))
	if err != nil {
		return "", err
	}
	code, err := optionalInt(response, 2)
	if err != nil {
		return "", err
	}
	if int32(code) != 0 {
		return "", fmt.Errorf("mini program package status %d", int32(code))
	}
	url, err := optionalBytes(response, 3)
	if err == nil && len(url) == 0 {
		err = errors.New("WeChat returned no package address")
	}
	return string(url), err
}

// MiniProgramLaunch opens the program as WeChat does. It returns the address and
// MD5 of WeChat's own JavaScript, which every program runs on.
func (s *Session) MiniProgramLaunch(ctx context.Context, a *Account, program MiniProgram) (string, string, error) {
	response, err := s.miniProgramRequest(ctx, a, 1122, pb(2, []byte(program.AppID)),
		pb(3, message(pv(1, 0), pv(2, uint64(program.Version)), pv(3, miniProgramScene))), pv(4, 1))
	if err != nil {
		return "", "", err
	}
	return decodeMiniProgramLibrary(response)
}

func decodeMiniProgramLibrary(response []byte) (string, string, error) {
	update, err := optionalBytes(response, 5)
	if err != nil {
		return "", "", err
	}
	url, err := optionalBytes(update, 2)
	if err != nil {
		return "", "", err
	}
	sum, err := optionalBytes(update, 3)
	if err == nil && (len(url) == 0 || len(sum) == 0) {
		err = errors.New("WeChat returned no base library")
	}
	return string(url), string(sum), err
}

func miniProgramCard(program MiniProgram, path string) (string, error) {
	card := struct {
		XMLName     xml.Name `xml:"appmsg"`
		AppID       string   `xml:"appid,attr"`
		SDK         string   `xml:"sdkver,attr"`
		Title       string   `xml:"title"`
		Description string   `xml:"des"`
		Type        int      `xml:"type"`
		ShowType    int      `xml:"showtype"`
		URL         string   `xml:"url"`
		SourceUser  string   `xml:"sourceusername"`
		SourceName  string   `xml:"sourcedisplayname"`
		Username    string   `xml:"weappinfo>username"`
		ProgramID   string   `xml:"weappinfo>appid"`
		ProgramType int      `xml:"weappinfo>type"`
		Version     uint32   `xml:"weappinfo>version"`
		Icon        string   `xml:"weappinfo>weappiconurl"`
		Path        string   `xml:"weappinfo>pagepath"`
		Service     int      `xml:"weappinfo>appservicetype"`
	}{SDK: "0", Title: program.Name, Type: 33, SourceUser: program.Username, SourceName: program.Name,
		URL:      "https://mp.weixin.qq.com/mp/waerrpage?appid=" + program.AppID + "&type=upgrade&upgradetype=3#wechat_redirect",
		Username: program.Username, ProgramID: program.AppID, ProgramType: 2, Version: program.Version, Icon: program.Icon, Path: path}
	data, err := xml.Marshal(card)
	return string(data), err
}

// SendMiniProgram sends a card that opens the program when tapped.
func (s *Session) SendMiniProgram(ctx context.Context, a *Account, peer string, program MiniProgram, path string) (Message, error) {
	if peer == "" || len(peer) > 256 || strings.ContainsAny(peer, "\x00\r\n") || len(path) > 2048 {
		return Message{}, errors.New("invalid mini program recipient or page")
	}
	content, err := miniProgramCard(program, path)
	if err != nil {
		return Message{}, err
	}
	return s.sendApp(ctx, a, peer, 33, content, "mini program card")
}
