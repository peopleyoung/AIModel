package trainingexec

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func testCommand(t *testing.T, body string) (*Command, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("test-owned POSIX adapter")
	}
	file := filepath.Join(t.TempDir(), "executor")
	raw := []byte("#!/bin/sh\n" + body + "\n")
	if err := os.WriteFile(file, raw, 0700); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	command, err := NewCommand(CommandConfig{Descriptor: Descriptor{ID: "test", CodeSHA256: strings.Repeat("a", 64), EnvironmentSHA256: strings.Repeat("b", 64)}, Executable: file, ExecutableSHA256: hex.EncodeToString(digest[:])})
	if err != nil {
		t.Fatal(err)
	}
	return command, file
}
func TestCommandSanitizesEnvironmentAndPinsExecutable(t *testing.T) {
	t.Setenv("DATABASE_URL", "must-not-reach-adapter")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "must-not-reach-adapter")
	t.Setenv("MULTICA_API_TOKEN", "must-not-reach-adapter")
	c, file := testCommand(t, `if [ -n "${DATABASE_URL}${AWS_SECRET_ACCESS_KEY}${MULTICA_API_TOKEN}" ]; then exit 9; fi
printf '%s' '{"version":1,"job_id":"test-job","state":"running"}'`)
	out, err := c.Call(context.Background(), Request{Version: 1, Operation: "ensure", RunID: "test-owned"})
	if err != nil || out.JobID != "test-job" {
		t.Fatalf("sanitized adapter: %+v %v", out, err)
	}
	if err = os.WriteFile(file, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Call(context.Background(), Request{Version: 1, Operation: "ensure"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal("changed executable accepted", err)
	}
}
func TestCommandRejectsMalformedAndUnboundedResponses(t *testing.T) {
	for name, body := range map[string]string{
		"unknown field": `printf '%s' '{"version":1,"job_id":"j","state":"running","secret":"x"}'`,
		"trailing":      `printf '%s' '{"version":1,"job_id":"j","state":"running"} {}'`,
		"invalid state": `printf '%s' '{"version":1,"job_id":"j","state":"magic"}'`,
		"overflow":      `head -c 1100000 /dev/zero`,
		"failure":       `exit 7`,
	} {
		t.Run(name, func(t *testing.T) {
			c, _ := testCommand(t, body)
			if _, err := c.Call(context.Background(), Request{Version: 1, Operation: "status"}); err == nil {
				t.Fatal("invalid response accepted")
			}
		})
	}
	c, _ := testCommand(t, `while :; do :; done`)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := c.Call(ctx, Request{Version: 1, Operation: "status"}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}
func TestResponseValidation(t *testing.T) {
	for _, r := range []Response{
		{Version: 1, State: "running"},
		{Version: 1, JobID: "j", State: "succeeded", Evaluation: &Evaluation{Device: "cpu", Metrics: map[string]float64{"accuracy": math.Inf(1)}}},
		{Version: 1, JobID: "j", State: "running", Evaluation: &Evaluation{Device: "cpu", Metrics: map[string]float64{"accuracy": 1}}},
	} {
		if ValidateResponse(r) == nil {
			t.Fatalf("accepted %+v", r)
		}
	}
	if err := ValidateResponse(Response{Version: 1, State: "cancelled"}); err != nil {
		t.Fatal("cancel tombstone before ensure", err)
	}
}
