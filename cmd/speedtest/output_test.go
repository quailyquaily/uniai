package main

import (
	"os"
	"testing"
	"time"
)

func TestWriteCSVReportsWriteFailure(t *testing.T) {
	if _, err := os.Stat("/dev/full"); err != nil {
		t.Skip("/dev/full is not available")
	}
	err := writeCSV("/dev/full", []testResult{{Name: "a", Provider: "openai", Model: "m", Runs: []attemptResult{{Index: 1, Duration: time.Second, OK: true}}}})
	if err == nil {
		t.Fatal("expected the failed write to be reported")
	}
}
