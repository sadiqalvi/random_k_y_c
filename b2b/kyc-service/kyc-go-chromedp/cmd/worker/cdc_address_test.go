package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// The worker binary itself refuses to start on a CDC address that has not passed
// both locks (ERRATA E20, owner 2026-11-27). Built and run as production runs it:
// a refusal that only a unit test saw would prove nothing about main.
func TestWorkerRefusesUnlockedCDCAddress(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the worker")
	}
	bin := filepath.Join(t.TempDir(), "worker")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	cases := []struct {
		name string
		env  []string
		want string
	}{
		{"address without the flag", []string{"KYC_CDC_BASE_URL=http://fake-cdc:8080"}, "KYC_ALLOW_FAKE_CDC"},
		{"flag with a public host", []string{"KYC_CDC_BASE_URL=https://cdc.example.com", "KYC_ALLOW_FAKE_CDC=true"}, "not loopback"},
		{"flag with a private address", []string{"KYC_CDC_BASE_URL=http://10.1.2.3:8080", "KYC_ALLOW_FAKE_CDC=true"}, "not loopback"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin)
			cmd.Env = append(cleanEnv(), c.env...)
			out, err := cmd.CombinedOutput()
			if ctx.Err() != nil {
				t.Fatalf("the worker kept running: it must stop at start\n%s", out)
			}
			if err == nil {
				t.Fatalf("the worker exited 0\n%s", out)
			}
			if !strings.Contains(string(out), "cdc address:") || !strings.Contains(string(out), c.want) {
				t.Fatalf("want a cdc address refusal naming %q, got:\n%s", c.want, out)
			}
			if strings.Contains(string(out), "store:") {
				t.Fatalf("the refusal must come before the store opens:\n%s", out)
			}
		})
	}
}

// cleanEnv: this process's environment without any KYC_, DATABASE_ or CDC
// setting a developer's shell may hold.
func cleanEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		k := strings.ToUpper(strings.SplitN(kv, "=", 2)[0])
		if strings.HasPrefix(k, "KYC_") || strings.HasPrefix(k, "DATABASE_") || strings.HasPrefix(k, "CGP_") || k == "REDIS_URL" {
			continue
		}
		out = append(out, kv)
	}
	return out
}
