package wechat_test

import (
	"context"
	"fmt"
	"log"
	"os"
	"time"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

// Log in with a QR code, then print new messages.
func Example() {
	ctx := context.Background()
	session, err := wechat.Connect(ctx, wechat.DefaultHost)
	if err != nil {
		log.Fatal(err)
	}
	login, err := session.StartLoginWithProfile(ctx, wechat.DefaultHost, wechat.AndroidTabletProfile)
	if err != nil {
		log.Fatal(err)
	}
	if err = os.WriteFile("login.png", login.Image, 0600); err != nil {
		log.Fatal(err)
	}
	fmt.Println("Scan login.png with WeChat on your phone.")
	for login.Status != 2 {
		time.Sleep(time.Second)
		if err = session.PollLogin(ctx, login); err != nil {
			log.Fatal(err)
		}
	}
	account, err := session.Authenticate(ctx, login)
	if err != nil {
		log.Fatal(err)
	}
	session.Close()

	// The account may be served by another host.
	if session, err = wechat.Connect(ctx, account.Host); err != nil {
		log.Fatal(err)
	}
	defer session.Close()
	var cursor []byte
	for more := true; more; {
		batch, err := session.Sync(ctx, account, cursor)
		if err != nil {
			log.Fatal(err)
		}
		for _, command := range batch.Commands {
			if command.ID != 5 {
				continue
			}
			if message, err := wechat.DecodeMessage(command.Payload, account.Username); err == nil {
				fmt.Println(message.Peer, message.Text)
			}
		}
		cursor, more = batch.Cursor, batch.Continue
	}
}
