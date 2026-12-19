package main

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSimulationProtection(t *testing.T) {
	for _, tool := range []string{"make", "timeout"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(err)
		}
	}
	for _, name := range []string{"ACT_STD_CMDLINE", "ACT_PATH", "ACT_TECH", "CAD_HOME"} {
		t.Setenv(name, "")
	}
	root := t.TempDir()
	binary := filepath.Join(root, "aak")
	if out, err := exec.Command("go", "build", "-o", binary, ".").CombinedOutput(); err != nil {
		t.Fatalf("build CLI: %v\n%s", err, out)
	}
	act := filepath.Join(root, "act")
	if err := os.MkdirAll(filepath.Join(act, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(act, "bin", "actsim"), `#!/bin/sh
set -eu
pass() { printf '[0] <mock> ACT_TEST_PASS\n'; }
pad() { head -c "$1" /dev/zero | tr '\000' x; }
case "$MODE" in
	exact) pass; pad 103 ;;
	flood) pass; pad 16384 ;;
	long) pad 12000; printf '\n'; pass ;;
	assert) pass; pad 12000; printf 'ASSERTION failed: mock\n' ;;
	error) pass; printf 'mock failure\n' >&2; exit 7 ;;
	timer) pass; sleep 5 ;;
	stubborn) trap '' TERM; pass; exec sleep 15 ;;
	self124) pass; exit 124 ;;
	selfkill) pass; kill -KILL $$ ;;
	term0) trap 'exit 0' TERM; pass; sleep 5 & wait ;;
	term7) trap 'exit 7' TERM; pass; sleep 5 & wait ;;
	held)
		pass
		sh -c 'trap "" TERM; echo "$$" > "$READY"; exec sleep 15' &
		while [ ! -s "$READY" ]; do sleep 0.01; done ;;
	block)
		pass
		sh -c 'trap "" TERM; echo "$$" > "$READY"; exec sleep 15' &
		wait ;;
esac
`, 0755)

	newProject := func(t *testing.T, name, timeout string) string {
		t.Helper()
		project := filepath.Join(root, name)
		if err := os.Mkdir(project, 0755); err != nil {
			t.Fatal(err)
		}
		if err := initProject(project); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(project, "aak.toml")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		updated := strings.Replace(string(data), "[designs.main]\n", "[designs.main]\nsim_timeout = \""+timeout+"\"\n", 1)
		if updated == string(data) {
			t.Fatal("template has no main design table")
		}
		writeTestFile(t, path, updated, 0644)
		return project
	}
	makeCommand := func(t *testing.T, project, mode, limit, ready string, flags ...string) *exec.Cmd {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		t.Cleanup(cancel)
		args := []string{"--project-dir", project, "--sim-log-limit", limit}
		args = append(args, flags...)
		cmd := exec.CommandContext(ctx, binary, append(args, "test", "main_test")...)
		cmd.Env = append(os.Environ(), "ACT_HOME="+act, "ACT_STD_CMDLINE=", "XDG_CACHE_HOME="+filepath.Join(root, "cache"),
			"MODE="+mode, "READY="+ready)
		return cmd
	}
	for _, tc := range []struct {
		name, limit, diagnostic string
		size                    int64
	}{
		{"exact", "128", "", 128},
		{"flood", "8192", "log size limit exceeded", 8192},
		{"long", "16384", "", 12026},
		{"assert", "16384", "simulation reported an error", 12048},
		{"error", "128", "exit status 7", 38},
		{"timer", "128", "exit status 124; whether SIM_TIMEOUT=", 25},
		{"stubborn", "128", "exit status 137; whether SIM_TIMEOUT=", 25},
		{"self124", "128", "exit status 124; whether SIM_TIMEOUT=", 25},
		{"selfkill", "128", "killed by SIGKILL; whether SIM_TIMEOUT=", 25},
		{"term0", "128", "exit status 124; whether SIM_TIMEOUT=", 25},
		{"term7", "128", "exit status 124; whether SIM_TIMEOUT=", 25},
		{"held", "128", "output drain timed out", 25},
	} {
		t.Run(tc.name, func(t *testing.T) {
			project := newProject(t, "project-"+tc.name, "0.2s")
			ready := filepath.Join(root, "ready-"+tc.name)
			out, err := makeCommand(t, project, tc.name, tc.limit, ready).CombinedOutput()
			logs, globErr := filepath.Glob(filepath.Join(project, "build/aak-toml/main/default/*/tests/main_test/run.*/sim.log"))
			if globErr != nil || len(logs) != 1 {
				t.Fatalf("log paths: %v, %v", logs, globErr)
			}
			if tc.diagnostic == "" {
				if err != nil || string(out) != "main_test: PASS (log: "+logs[0]+")\n" {
					t.Fatalf("expected summary: %v, %q", err, out)
				}
			} else if err == nil || !bytes.Contains(out, []byte(tc.diagnostic)) ||
				!bytes.Contains(out, []byte("/sim.log")) || len(out) > diagnosticBytes+1024 ||
				bytes.Contains(out, []byte("main_test: PASS")) || bytes.Count(out, []byte("aak: test ")) != 1 {
				t.Fatalf("expected bounded failure for %s: %v, %q", tc.name, err, out)
			}
			info, err := os.Stat(logs[0])
			if err != nil || info.Size() != tc.size {
				t.Fatalf("log stat: %v, want %d bytes, err %v", info, tc.size, err)
			}
			if tc.name == "held" {
				assertStopped(t, ready)
			}
		})
	}

	// Different profiles may run the same test concurrently; their limits and
	// logs must remain independent.
	t.Run("parallel", func(t *testing.T) {
		project := newProject(t, "project-parallel", "0.2s")
		writeTestFile(t, filepath.Join(project, "aak.toml"), `schema_version = 1
[designs.main]
source = "src/main.act"
top = "main"
flow = "chp"
profiles = ["default", "fast", "slow"]
sim_test = "main_test"
sim_timeout = "0.2s"
[profiles.fast]
[profiles.slow]
`, 0644)
		good := makeCommand(t, project, "long", "16384", "", "--profile", "fast")
		bad := makeCommand(t, project, "flood", "64", "", "--profile", "slow")
		var goodOut bytes.Buffer
		good.Stdout, good.Stderr = &goodOut, &goodOut
		if err := good.Start(); err != nil {
			t.Fatal(err)
		}
		badOut, badErr := bad.CombinedOutput()
		goodErr := good.Wait()
		goodLogs, globErr := filepath.Glob(filepath.Join(project, "build/aak-toml/main/fast/*/tests/main_test/run.*/sim.log"))
		if globErr != nil || len(goodLogs) != 1 {
			t.Fatalf("parallel pass logs: %v, %v", goodLogs, globErr)
		}
		if goodErr != nil || goodOut.String() != "main_test: PASS (log: "+goodLogs[0]+")\n" {
			t.Fatalf("parallel pass: %v, %s", goodErr, &goodOut)
		}
		if badErr == nil || !bytes.Contains(badOut, []byte("log size limit exceeded (64 bytes)")) {
			t.Fatalf("parallel failure: %v, %s", badErr, badOut)
		}
		for _, line := range strings.Split(string(badOut), "\n") {
			const marker = "(log: "
			if i := strings.Index(line, marker); i >= 0 && strings.HasSuffix(line, ")") {
				info, err := os.Stat(strings.TrimSuffix(line[i+len(marker):], ")"))
				if err != nil || info.Size() != 64 {
					t.Fatalf("immutable log path: %v, %v", info, err)
				}
				return
			}
		}
		t.Fatalf("no failure log path in %s", badOut)
	})

	for _, name := range []string{"deadline", "cancel"} {
		t.Run(name, func(t *testing.T) {
			project := newProject(t, "project-"+name, "5s")
			ready := filepath.Join(root, "ready-"+name)
			if name == "deadline" {
				out, err := makeCommand(t, project, "block", "128", ready, "--timeout=1s").CombinedOutput()
				if err == nil || !bytes.Contains(out, []byte("deadline exceeded")) ||
					!bytes.Contains(out, []byte("/sim.log")) || bytes.Contains(out, []byte("main_test: PASS")) {
					t.Fatalf("deadline: %v, %s", err, out)
				}
			} else {
				cmd := makeCommand(t, project, "block", "128", ready)
				var out bytes.Buffer
				cmd.Stdout, cmd.Stderr = &out, &out
				if err := cmd.Start(); err != nil {
					t.Fatal(err)
				}
				_, readyErr := waitForFile(ready)
				signalErr := cmd.Process.Signal(os.Interrupt)
				if err := cmd.Wait(); err == nil || readyErr != nil || signalErr != nil ||
					!strings.Contains(out.String(), "canceled") || !strings.Contains(out.String(), "/sim.log") ||
					strings.Contains(out.String(), "main_test: PASS") {
					t.Fatalf("cancel: wait %v, ready %v, signal %v, output %s", err, readyErr, signalErr, &out)
				}
			}
			assertStopped(t, ready)
		})
	}
}

func waitForFile(path string) ([]byte, error) {
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			return data, nil
		}
	}
	return nil, fmt.Errorf("timed out reading %s", path)
}

func assertStopped(t *testing.T, ready string) {
	t.Helper()
	pid, err := waitForFile(ready)
	if err != nil {
		t.Fatal(err)
	}
	stat := filepath.Join("/proc", strings.TrimSpace(string(pid)), "stat")
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(stat); os.IsNotExist(err) {
			return
		}
	}
	t.Fatalf("descendant %s was not reaped", pid)
}

type slowOutput struct {
	bytes.Buffer
}

func (w *slowOutput) Write(p []byte) (int, error) {
	time.Sleep(time.Second)
	return w.Buffer.Write(p)
}

func TestSupervisorSlowOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	var out slowOutput
	cmd := exec.Command("sh", "-c", "echo hi")
	if err := supervise(ctx, cmd, &out, &bytes.Buffer{}, true); err != nil {
		t.Fatal(err)
	}
	if out.String() != "hi\n" {
		t.Fatalf("incomplete output: %q", out.String())
	}
}

type blockedOutput chan struct{}

func (w blockedOutput) Write(p []byte) (int, error) {
	<-w
	return len(p), nil
}

func TestSupervisorBoundsBlockedOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	out := make(blockedOutput)
	defer close(out)
	cmd := exec.Command("sh", "-c", "echo hi")
	if err := supervise(ctx, cmd, out, nil, false); err != errOutputDrain {
		t.Fatalf("expected drain timeout, got %v", err)
	}
}

func TestSupervisorReapsSilentOrphan(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	ready := filepath.Join(t.TempDir(), "pid")
	cmd := exec.Command("sh", "-c", `sleep 10 </dev/null >/dev/null 2>&1 & echo "$!" > "$1"`, "sh", ready)
	if err := supervise(ctx, cmd, &bytes.Buffer{}, &bytes.Buffer{}, true); err != nil {
		t.Fatal(err)
	}
	assertStopped(t, ready)
}
