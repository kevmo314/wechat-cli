package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/kevmo314/wechat-cli/pkg/wechat"
)

const contactsUsage = `Usage: wechat contacts [COMMAND] [OPTIONS]

  (no command)                         List users seen by read
  search   --query TEXT [--json]       Search contacts you already have
  find     --id ID [--json]            Look up someone by WeChat ID or phone
  add      --id ID [--message TEXT]    Send someone a contact request
  requests [--json]                    List requests you have received
  accept   --id ID                     Accept a request

find and add need an exact WeChat ID or phone number. WeChat restricts
accounts that look up or add many people.
`

func contactsCommand(ctx context.Context, s nativeStore, args []string) error {
	command := args[0]
	if command == "help" || command == "--help" || command == "-h" {
		fmt.Print(contactsUsage)
		return nil
	}
	f := flags("contacts " + command)
	var query, id, text string
	var asJSON bool
	switch command {
	case "search":
		f.StringVar(&query, "query", "", "name, remark, alias, or ID to search for")
	case "find", "add":
		f.StringVar(&id, "id", "", "exact WeChat ID or phone number")
	case "accept":
		f.StringVar(&id, "id", "", "ID shown by wechat contacts requests")
	case "requests":
	default:
		return fmt.Errorf("unknown contacts command %q; use wechat contacts --help", command)
	}
	switch command {
	case "add":
		f.StringVar(&text, "message", "", "message shown with the request")
	case "search", "find", "requests":
		f.BoolVar(&asJSON, "json", false, "print one JSON object per line")
	}
	if err := parse(f, args[1:]); err != nil {
		return err
	}
	query, id = strings.TrimSpace(query), strings.TrimSpace(id)
	if command == "search" && query == "" {
		return errors.New("--query is required")
	}
	if (command == "find" || command == "add" || command == "accept") && id == "" {
		return errors.New("--id is required")
	}
	state, err := s.state()
	if err != nil {
		return err
	}
	if state.Account == nil {
		return errors.New("not logged in; run wechat login")
	}
	snapshot, err := s.chatSnapshot(state.Account.Username)
	if err != nil {
		return err
	}
	switch command {
	case "search":
		return printContacts(searchContacts(snapshot, query), asJSON)
	case "requests":
		return printContactRequests(contactRequests(snapshot), asJSON)
	case "accept":
		request, err := findContactRequest(contactRequests(snapshot), id)
		if err != nil {
			return err
		}
		if err = withNativeSession(ctx, s, func(session *wechat.Session, account *wechat.Account) error {
			return session.AcceptContact(ctx, account, request.ContactRequest)
		}); err != nil {
			return err
		}
		fmt.Printf("Accepted %s.\n", contactLabel(request.Nickname, request.Username))
		return nil
	}
	var found []wechat.FoundContact
	err = withNativeSession(ctx, s, func(session *wechat.Session, account *wechat.Account) error {
		var err error
		if found, err = session.FindContacts(ctx, account, id); err != nil || command == "find" {
			return err
		}
		person, err := contactToAdd(found, snapshot.Contacts, account.Username)
		if err != nil {
			return err
		}
		return session.RequestContact(ctx, account, person, text)
	})
	if err != nil {
		return err
	}
	if command == "add" {
		fmt.Printf("Sent a contact request to %s.\n", contactLabel(found[0].Nickname, id))
		return nil
	}
	return printFoundContacts(found, snapshot.Contacts, asJSON)
}

// isContact is false for people known only from a shared group.
func isContact(c wechat.Contact) bool { return c.Flags&1 != 0 }

func contactMatches(peer string, c wechat.Contact, name, query string) bool {
	text := strings.Join([]string{peer, c.Nickname, c.Remark, c.Alias, name}, " ")
	return strings.Contains(strings.ToLower(text), strings.ToLower(query))
}

func contactLabel(name, id string) string {
	if name = oneLine(name); name == "" {
		return oneLine(id)
	}
	return name
}

func searchContacts(snapshot chatSnapshot, query string) []wechat.Contact {
	known := map[string]wechat.Contact{}
	for _, m := range snapshot.Messages {
		if m.Peer != "" && visibleChatMessage(m) {
			known[m.Peer] = wechat.Contact{Username: m.Peer}
		}
	}
	for peer, c := range snapshot.Contacts {
		known[peer] = c
	}
	result := []wechat.Contact{}
	for peer, c := range known {
		if contactMatches(peer, c, "", query) {
			result = append(result, c)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Username < result[j].Username })
	return result
}

type receivedRequest struct {
	wechat.ContactRequest
	Accepted bool `json:"accepted"`
}

// contactRequests lists the latest request from each person, newest first.
func contactRequests(snapshot chatSnapshot) []receivedRequest {
	latest := map[string]wechat.ContactRequest{}
	for _, m := range snapshot.Messages {
		if r, ok := wechat.ContactRequestFrom(m); ok && r.Timestamp >= latest[r.Username].Timestamp {
			latest[r.Username] = r
		}
	}
	result := []receivedRequest{}
	for _, r := range latest {
		result = append(result, receivedRequest{r, isContact(snapshot.Contacts[r.Username])})
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Timestamp == result[j].Timestamp {
			return result[i].Username < result[j].Username
		}
		return result[i].Timestamp > result[j].Timestamp
	})
	return result
}

func findContactRequest(requests []receivedRequest, id string) (receivedRequest, error) {
	for _, r := range requests {
		if r.Username == id || (r.Alias != "" && r.Alias == id) {
			// Accepted can be out of date if the contact was removed since.
			return r, nil
		}
	}
	return receivedRequest{}, errors.New("no request from this ID; run wechat read, then wechat contacts requests")
}

func contactToAdd(found []wechat.FoundContact, contacts map[string]wechat.Contact, owner string) (wechat.FoundContact, error) {
	switch {
	case len(found) == 0:
		return wechat.FoundContact{}, errors.New("no user has this ID")
	case len(found) > 1:
		return wechat.FoundContact{}, errors.New("several users match; use a WeChat ID")
	case found[0].Username == owner:
		return wechat.FoundContact{}, errors.New("this is your own account")
	case isContact(contacts[found[0].Username]):
		return wechat.FoundContact{}, errors.New("this person is already a contact")
	}
	return found[0], nil
}

func contactRequestText(m wechat.Message) string {
	r, ok := wechat.ContactRequestFrom(m)
	if !ok {
		return "Contact request"
	}
	text := "Contact request from " + contactLabel(r.Nickname, r.Username)
	if note := oneLine(r.Message); note != "" {
		text += ": " + note
	}
	return text
}

func printJSONLines[T any](items []T) error {
	for _, item := range items {
		if err := json.NewEncoder(os.Stdout).Encode(item); err != nil {
			return err
		}
	}
	return nil
}

func printContacts(contacts []wechat.Contact, asJSON bool) error {
	if asJSON {
		return printJSONLines(contacts)
	}
	for _, c := range contacts {
		// A remark is the user's own name for someone, so show it first.
		names := []string{}
		for _, name := range []string{c.Remark, c.Nickname, c.Alias} {
			if name = oneLine(name); name != "" {
				names = append(names, name)
			}
		}
		fmt.Printf("%s\t%s\n", oneLine(c.Username), strings.Join(names, " · "))
	}
	return nil
}

func printContactRequests(requests []receivedRequest, asJSON bool) error {
	if asJSON {
		return printJSONLines(requests)
	}
	for _, r := range requests {
		status := "waiting"
		if r.Accepted {
			status = "accepted"
		}
		fmt.Printf("%s\t%s\t%s\t%s\t%s\n", time.Unix(int64(r.Timestamp), 0).Format("2006-01-02 15:04"), status,
			oneLine(r.Username), oneLine(r.Nickname), oneLine(r.Message))
	}
	return nil
}

func printFoundContacts(found []wechat.FoundContact, contacts map[string]wechat.Contact, asJSON bool) error {
	if len(found) == 0 {
		return errors.New("no user has this ID")
	}
	if asJSON {
		return printJSONLines(found)
	}
	for _, c := range found {
		fmt.Println(contactLabel(c.Nickname, c.Username))
		for _, line := range [][2]string{{"WeChat ID", c.Alias}, {"Region", strings.Join(strings.Fields(c.City+" "+c.Province+" "+c.Country), " ")}, {"Signature", c.Signature}} {
			if value := oneLine(line[1]); value != "" {
				fmt.Printf("  %s: %s\n", line[0], value)
			}
		}
		if isContact(contacts[c.Username]) {
			fmt.Println("  Already a contact")
		}
	}
	return nil
}
