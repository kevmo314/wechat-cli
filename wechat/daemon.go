package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"time"
)

const (
	defaultPollInterval = time.Minute
	minPollInterval     = 5 * time.Second
	// WeChat only returns about a day of messages, so polling less often than
	// this would lose some.
	maxPollInterval = 12 * time.Hour
	maxPollBackoff  = 30 * time.Minute
	// Pause between pages so a command waiting for the reader lock can take it.
	daemonPagePause = 500 * time.Millisecond
)

func checkPollInterval(interval time.Duration) error {
	if interval < minPollInterval || interval > maxPollInterval {
		return fmt.Errorf("interval must be between %s and %s", minPollInterval, maxPollInterval)
	}
	return nil
}

// daemonCommand polls until interrupted. It logs counts, never message text,
// because its output normally goes to a service log.
func daemonCommand(ctx context.Context, store Store, s nativeStore, args []string) error {
	f := flags("daemon")
	interval := f.Duration("interval", defaultPollInterval, "time between polls")
	if err := parse(f, args); err != nil {
		return err
	}
	if err := checkPollInterval(*interval); err != nil {
		return err
	}
	return pollLoop(ctx, *interval, os.Stderr, func(ctx context.Context) (int, error) {
		return pollOnce(ctx, store, s)
	})
}

// pollLoop survives errors, including an expired login, so that it recovers by
// itself once the network returns or the user logs in again.
func pollLoop(ctx context.Context, interval time.Duration, log io.Writer, poll func(context.Context) (int, error)) error {
	fmt.Fprintf(log, "Polling WeChat every %s.\n", interval)
	failures := 0
	for {
		count, err := poll(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if count > 0 {
			fmt.Fprintf(log, "Archived %d messages.\n", count)
		}
		delay := interval
		if err != nil {
			failures++
			delay = pollBackoff(interval, failures)
			fmt.Fprintf(log, "Poll failed; retrying in %s: %v\n", delay, err)
		} else {
			if failures > 0 {
				fmt.Fprintln(log, "Polling recovered.")
			}
			failures = 0
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func pollBackoff(interval time.Duration, failures int) time.Duration {
	delay := interval
	for i := 1; i < failures && delay < maxPollBackoff; i++ {
		delay *= 2
	}
	return max(interval, min(delay, maxPollBackoff))
}

// pollOnce drains the available pages. The reader lock is released between
// pages and polls so the TUI and other commands still work; while one of them
// holds the lock, it is synchronizing and this poll is skipped.
func pollOnce(ctx context.Context, store Store, s nativeStore) (int, error) {
	state, err := s.state()
	if err != nil {
		return 0, err
	}
	if state.Account == nil {
		return 0, errors.New("not logged in; run wechat login")
	}
	service := &chatService{store: s, owner: state.Account.Username}
	defer service.close()
	count := 0
	for {
		reader, err := store.tryReaderLock()
		if errors.Is(err, errReaderBusy) {
			return count, nil
		}
		if err != nil {
			return count, err
		}
		result := service.sync(ctx)
		reader.Close()
		count += len(result.Messages)
		if result.Err != nil || !result.More {
			return count, result.Err
		}
		select {
		case <-ctx.Done():
			return count, ctx.Err()
		case <-time.After(daemonPagePause):
		}
	}
}
