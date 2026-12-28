package main

import (
	"os"
	"testing"
)

func TestMain(m *testing.M) {
	readerLockWait = 0
	os.Exit(m.Run())
}
