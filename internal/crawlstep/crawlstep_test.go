package crawlstep

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	repoRoot                = "../.."
	scriptRelPath           = ".github/scripts/crawl-step.sh"
	createCrawlRunsSQL      = "CREATE TABLE crawl_runs (id TEXT, outcome TEXT, request_count INTEGER, started_at INTEGER)"
	outcomeSourcesStopped   = "sources-stopped"
	outcomeDone             = "done"
	outcomeMaxDuration      = "max-duration"
	actionStop              = "stop"
	actionPartial           = "partial"
	actionPublish           = "publish"
	actionContinue          = "continue"
	actionWait              = "wait"
	indexPartial            = "partial"
	indexComplete           = "complete"
	sourceThanhcaviet       = "thanhcaviet"
	sourceDieuca            = "dieuca"
	sourceMthien            = "mthien"
	reasonRobotsUnavailable = "robots-unavailable"
	reasonHostPaused        = "host-paused"
	noProgressReason        = "no progress: sources-stopped with 0 requests"
	zeroRetry               = "0001-01-01T00:00:00.000Z"
	futureRetry             = "2099-01-01T00:00:00.000Z"
	pastRetry               = "2000-01-01T00:00:00.000Z"
	logPrefix               = "2026/12/06 19:15:33 "
	infoLine                = logPrefix + "INFO crawl progress requests=5"
)

// The fake records a crawl_runs row like hymncrawl does, then prints the log lines read from log.txt.
const fakeHymncrawl = `#!/usr/bin/env bash
set -euo pipefail
state=""
while [ $# -gt 0 ]; do
  if [ "$1" = "-state" ]; then state="$2"; fi
  shift
done
sqlite3 "$state" "INSERT INTO crawl_runs (outcome, request_count, started_at) VALUES ('%s', %d, 1)"
cat "$(dirname "$0")/log.txt"
exit %d
`

type fakeRun struct {
	outcome  string
	requests int
	exit     int
	log      []string
}

type crawlResult struct {
	exit   int
	out    map[string]string
	output string
}

func stopLine(source, reason string) string {
	return stopLineAt(source, reason, zeroRetry)
}

func stopLineAt(source, reason, retryAt string) string {
	return logPrefix + "WARN source stopped for this run source=" + source + " reason=" + reason +
		" retry_at=" + retryAt + ` error="context deadline exceeded"`
}

func requireTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"bash", "sqlite3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s not on PATH", tool)
		}
	}
}

func runCrawlStep(t *testing.T, run fakeRun) crawlResult {
	t.Helper()
	fakeDir := t.TempDir()
	stateDir := t.TempDir()
	runnerTemp := t.TempDir()
	outFile := filepath.Join(t.TempDir(), "github_output")

	db := filepath.Join(stateDir, "state.sqlite")
	if out, err := exec.Command("sqlite3", db, createCrawlRunsSQL).CombinedOutput(); err != nil {
		t.Fatalf("create state db: %v: %s", err, out)
	}
	writeFile(t, filepath.Join(fakeDir, "log.txt"), strings.Join(run.log, "\n")+"\n", 0o644)
	fake := filepath.Join(fakeDir, "hymncrawl")
	writeFile(t, fake, fmt.Sprintf(fakeHymncrawl, run.outcome, run.requests, run.exit), 0o755)

	script, err := filepath.Abs(filepath.Join(repoRoot, scriptRelPath))
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", script)
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(),
		"STATE_DIR="+stateDir,
		"RUNNER_TEMP="+runnerTemp,
		"GITHUB_OUTPUT="+outFile,
		"GITHUB_STEP_SUMMARY=",
		"MAX_DURATION=330m",
		"MIN_SPACING=5s",
		"CHAIN=0",
		"MAX_CHAIN=8",
		"HYMNCRAWL="+fake,
	)
	output, err := cmd.CombinedOutput()
	var exitErr *exec.ExitError
	if err != nil && !errors.As(err, &exitErr) {
		t.Fatalf("run crawl-step.sh: %v", err)
	}

	leftovers, err := os.ReadDir(runnerTemp)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Errorf("RUNNER_TEMP has leftover files: %v", leftovers)
	}

	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		key, value, _ := strings.Cut(line, "=")
		out[key] = value
	}
	return crawlResult{exit: cmd.ProcessState.ExitCode(), out: out, output: string(output)}
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func TestCrawlStepDecisions(t *testing.T) {
	requireTools(t)
	cases := []struct {
		name       string
		run        fakeRun
		wantExit   int
		wantAction string
		wantIndex  string
		wantReason string
	}{
		{
			name:       "sources stopped with progress publishes partial index naming the source",
			run:        fakeRun{outcome: outcomeSourcesStopped, requests: 5, log: []string{stopLine(sourceThanhcaviet, "unreachable")}},
			wantAction: actionPartial,
			wantIndex:  indexPartial,
			wantReason: "sources stopped: thanhcaviet (unreachable)",
		},
		{
			name: "repeated stops are listed once in first-seen order",
			run: fakeRun{outcome: outcomeSourcesStopped, requests: 5, log: []string{
				stopLine(sourceThanhcaviet, "unreachable"),
				infoLine,
				stopLine(sourceThanhcaviet, "unreachable"),
				stopLine(sourceDieuca, "host-paused"),
			}},
			wantAction: actionPartial,
			wantIndex:  indexPartial,
			wantReason: "sources stopped: thanhcaviet (unreachable), dieuca (host-paused)",
		},
		{
			name:       "sources stopped without stop lines falls back to unknown",
			run:        fakeRun{outcome: outcomeSourcesStopped, requests: 5, log: []string{infoLine}},
			wantAction: actionPartial,
			wantIndex:  indexPartial,
			wantReason: "sources stopped: unknown",
		},
		{
			name:       "sources stopped with zero requests makes no progress",
			run:        fakeRun{outcome: outcomeSourcesStopped, requests: 0},
			wantAction: actionStop,
			wantReason: noProgressReason,
		},
		{
			name:       "zero requests with every source waiting succeeds without an index",
			run:        fakeRun{outcome: outcomeSourcesStopped, requests: 0, log: []string{stopLineAt(sourceMthien, reasonRobotsUnavailable, futureRetry)}},
			wantAction: actionWait,
			wantReason: "sources waiting: mthien (robots-unavailable until 2099-01-01T00:00:00.000Z)",
		},
		{
			name: "waiting sources are listed once in first-seen order",
			run: fakeRun{outcome: outcomeSourcesStopped, requests: 0, log: []string{
				stopLineAt(sourceMthien, reasonRobotsUnavailable, futureRetry),
				infoLine,
				stopLineAt(sourceMthien, reasonRobotsUnavailable, futureRetry),
				stopLineAt(sourceDieuca, reasonHostPaused, futureRetry),
			}},
			wantAction: actionWait,
			wantReason: "sources waiting: mthien (robots-unavailable until 2099-01-01T00:00:00.000Z), dieuca (host-paused until 2099-01-01T00:00:00.000Z)",
		},
		{
			name: "zero requests with a source stopped without retry time makes no progress",
			run: fakeRun{outcome: outcomeSourcesStopped, requests: 0, log: []string{
				stopLineAt(sourceMthien, reasonRobotsUnavailable, futureRetry),
				stopLine(sourceDieuca, "bot-challenge"),
			}},
			wantAction: actionStop,
			wantReason: noProgressReason,
		},
		{
			name:       "zero requests with a past retry time makes no progress",
			run:        fakeRun{outcome: outcomeSourcesStopped, requests: 0, log: []string{stopLineAt(sourceMthien, reasonRobotsUnavailable, pastRetry)}},
			wantAction: actionStop,
			wantReason: noProgressReason,
		},
		{
			name:       "waiting source with progress still publishes partial index",
			run:        fakeRun{outcome: outcomeSourcesStopped, requests: 5, log: []string{stopLineAt(sourceMthien, reasonRobotsUnavailable, futureRetry)}},
			wantAction: actionPartial,
			wantIndex:  indexPartial,
			wantReason: "sources stopped: mthien (robots-unavailable)",
		},
		{
			name:       "done publishes complete index",
			run:        fakeRun{outcome: outcomeDone, requests: 10},
			wantAction: actionPublish,
			wantIndex:  indexComplete,
		},
		{
			name:       "non-zero hymncrawl exit stops with its status",
			run:        fakeRun{outcome: outcomeDone, requests: 10, exit: 3},
			wantExit:   3,
			wantAction: actionStop,
			wantReason: "hymncrawl exited 3",
		},
		{
			name:       "max-duration with progress continues the chain",
			run:        fakeRun{outcome: outcomeMaxDuration, requests: 10},
			wantAction: actionContinue,
			wantIndex:  indexPartial,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runCrawlStep(t, tc.run)
			if got.exit != tc.wantExit {
				t.Errorf("exit = %d, want %d\n%s", got.exit, tc.wantExit, got.output)
			}
			if got.out["action"] != tc.wantAction {
				t.Errorf("action = %q, want %q\n%s", got.out["action"], tc.wantAction, got.output)
			}
			if got.out["index"] != tc.wantIndex {
				t.Errorf("index = %q, want %q\n%s", got.out["index"], tc.wantIndex, got.output)
			}
			if got.out["reason"] != tc.wantReason {
				t.Errorf("reason = %q, want %q\n%s", got.out["reason"], tc.wantReason, got.output)
			}
		})
	}
}
