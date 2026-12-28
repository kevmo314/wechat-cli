package wechat

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	MaxUploadBytes  = 25 * 1000 * 1000
	uploadChunkSize = 50000
)

type fileApp struct {
	XMLName     xml.Name `xml:"appmsg"`
	AppID       string   `xml:"appid,attr"`
	SDK         string   `xml:"sdkver,attr"`
	Title       string   `xml:"title"`
	Description string   `xml:"des"`
	Action      string   `xml:"action"`
	Type        int      `xml:"type"`
	ShowType    int      `xml:"showtype"`
	Content     string   `xml:"content"`
	URL         string   `xml:"url"`
	Attach      struct {
		Length    int    `xml:"totallen"`
		ID        string `xml:"attachid"`
		Extension string `xml:"fileext"`
	} `xml:"appattach"`
	MD5 string `xml:"md5"`
}

func validUpload(destination, name string, size int) error {
	if destination == "" || len(destination) > 256 || strings.ContainsAny(destination, "\x00\r\n") {
		return errors.New("invalid file recipient")
	}
	if name == "" || len(name) > 255 || !utf8.ValidString(name) || containsControl(name) || strings.ContainsAny(name, `/\`) {
		return errors.New("invalid file name")
	}
	if size == 0 || size > MaxUploadBytes {
		return fmt.Errorf("file must contain 1–%d bytes", MaxUploadBytes)
	}
	return nil
}

func fileContent(name, mediaID, digest string, size int) (string, error) {
	app := fileApp{SDK: "0", Title: name, Type: 6, MD5: digest}
	app.Attach.Length = size
	app.Attach.ID = mediaID
	app.Attach.Extension = strings.TrimPrefix(filepath.Ext(name), ".")
	data, err := xml.Marshal(app)
	return string(data), err
}

// uploadChunks submits data in order and returns the media ID from the last
// response. Nothing is visible to a recipient until a message references it.
func uploadChunks(base []byte, owner, clientID, digest string, data []byte, call func([]byte) ([]byte, error)) (string, error) {
	total := uint64(len(data))
	mediaID := ""
	for offset := 0; offset < len(data); offset += uploadChunkSize {
		chunk := data[offset:min(offset+uploadChunkSize, len(data))]
		response, err := call(message(pb(1, base), pb(2, nil), pv(3, 0), pb(4, []byte(clientID)), pb(5, []byte(owner)), pv(6, total), pv(7, uint64(offset)), pv(8, uint64(len(chunk))), pb(9, buffer(chunk)), pv(10, 6), pb(11, []byte(digest))))
		if err != nil {
			return "", err
		}
		if err = requireSuccess(response); err != nil {
			return "", err
		}
		echo, err := optionalBytes(response, 4)
		if err != nil {
			return "", err
		}
		if len(echo) > 0 && string(echo) != clientID {
			return "", errors.New("upload response identity mismatch")
		}
		size, err := optionalInt(response, 6)
		if err != nil {
			return "", err
		}
		if size != 0 && size != total {
			return "", errors.New("upload response size mismatch")
		}
		id, err := optionalBytes(response, 3)
		if err != nil {
			return "", err
		}
		mediaID = string(id)
	}
	if mediaID == "" || len(mediaID) > 4096 || containsControl(mediaID) {
		return "", errors.New("upload finished without a usable media ID")
	}
	return mediaID, nil
}

// SendFile uploads data and then submits one file message referencing it.
func (s *Session) SendFile(ctx context.Context, a *Account, destination, name string, data []byte) (Message, error) {
	if err := a.Validate(); err != nil {
		return Message{}, err
	}
	if err := validUpload(destination, name, len(data)); err != nil {
		return Message{}, err
	}
	random, err := randomBytes(16)
	if err != nil {
		return Message{}, err
	}
	hash := md5.Sum(data)
	digest := hex.EncodeToString(hash[:])
	p, _ := profileFor(a.Profile)
	base := p.baseRequest(a.Device, uint64(a.UIN), 0)
	mediaID, err := uploadChunks(base, a.Username, "wechat-cli-"+hex.EncodeToString(random), digest, data, func(request []byte) ([]byte, error) {
		return s.authenticated(ctx, a, 0, 220, request)
	})
	if err != nil {
		return Message{}, fmt.Errorf("file upload failed; no message was sent: %w", err)
	}
	content, err := fileContent(name, mediaID, digest, len(data))
	if err != nil {
		return Message{}, err
	}
	return s.sendApp(ctx, a, destination, 6, content, "file send")
}
