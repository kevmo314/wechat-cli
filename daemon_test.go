package main

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/kevmo314/wechat-cli/internal/native"
)

func TestPollLoopSurvivesErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var log bytes.Buffer
	calls := 0
	err := pollLoop(ctx, time.Millisecond, &log, func(context.Context) (int, error) {
		calls++
		switch calls {
		case 1, 2:
			return 0, errors.New("offline")
		case 3:
			return 7, nil
		}
		cancel()
		return 0, nil
	})
	if !errors.Is(err, context.Canceled) || calls != 4 {
		t.Fatalf("loop stopped early: calls=%d err=%v", calls, err)
	}
	for _, want := range []string{"offline", "Archived 7 messages", "recovered"} {
		if !strings.Contains(log.String(), want) {
			t.Fatalf("log lacks %q: %s", want, log.String())
		}
	}
}

func TestPollBackoff(t *testing.T) {
	for _, tc := range []struct {
		interval time.Duration
		failures int
		want     time.Duration
	}{
		{time.Minute, 1, time.Minute},
		{time.Minute, 3, 4 * time.Minute},
		{time.Minute, 1000, maxPollBackoff},
		{2 * time.Hour, 5, 2 * time.Hour},
	} {
		if got := pollBackoff(tc.interval, tc.failures); got != tc.want {
			t.Errorf("pollBackoff(%s, %d) = %s, want %s", tc.interval, tc.failures, got, tc.want)
		}
	}
}

func TestPollYieldsToAnotherReader(t *testing.T) {
	store := Store{t.TempDir()}
	saveProfileFixture(t, store, native.AndroidTabletProfile)
	lock, err := store.readerLock()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	s, err := openNativeStore(store)
	if err != nil {
		t.Fatal(err)
	}
	if count, err := pollOnce(context.Background(), store, s); count != 0 || err != nil {
		t.Fatalf("busy poll was not skipped: %d %v", count, err)
	}
}

func TestReaderLockWaitsForPoll(t *testing.T) {
	previous := readerLockWait
	readerLockWait = 5 * time.Second
	defer func() { readerLockWait = previous }()
	store := Store{t.TempDir()}
	poll, err := store.tryReaderLock()
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(200*time.Millisecond, func() { poll.Close() })
	lock, err := store.readerLock()
	if err != nil {
		t.Fatalf("a brief poll blocked another reader: %v", err)
	}
	lock.Close()
}

func TestInstallRequiresLogin(t *testing.T) {
	if _, err := serviceFile(); err != nil {
		t.Skip(err)
	}
	err := run(context.Background(), []string{"--config-dir", t.TempDir(), "install"})
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("install accepted a missing login: %v", err)
	}
}

func TestPollIntervalLimits(t *testing.T) {
	for _, command := range []string{"install", "daemon"} {
		for _, interval := range []string{"1s", "24h"} {
			err := run(context.Background(), []string{"--config-dir", t.TempDir(), command, "--interval", interval})
			if err == nil || !strings.Contains(err.Error(), "interval must be") {
				t.Errorf("%s accepted interval %s: %v", command, interval, err)
			}
		}
	}
}

func TestServiceDefinitionsEscapeArguments(t *testing.T) {
	args := daemonArguments("/opt/my apps/wechat", `/home/a%b/$c/"d"/<e>&f`, native.AndroidTabletProfile, time.Minute)
	unit := systemdService(args)
	want := `ExecStart="/opt/my apps/wechat" "--config-dir" "/home/a%%b/$$c/\"d\"/<e>&f" "--profile" "android-tablet" "daemon" "--interval" "1m0s"`
	if !strings.Contains(unit, want+"\n") {
		t.Fatalf("unexpected unit:\n%s", unit)
	}
	decoder := xml.NewDecoder(strings.NewReader(launchdPlist(args, "/tmp/log")))
	var values []string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if text, ok := token.(xml.CharData); ok {
			values = append(values, string(text))
		}
	}
	for _, arg := range args {
		found := false
		for _, value := range values {
			found = found || value == arg
		}
		if !found {
			t.Errorf("plist lost argument %q", arg)
		}
	}
}
