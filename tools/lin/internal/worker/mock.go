package worker

import (
	"bytes"
	"fmt"
	"os"
	"time"
	"unicode/utf8"
)

// executeMock is the built-in reference harness. It exists so the worker/outbox
// protocol can be exercised offline with no external binary and so the drills
// can produce deterministic, inspectable outputs. The mock ops are part of the
// worker's allowlist; an unknown op is refused by ValidateTask.
func executeMock(task *Task, workDir string, env []string) (harnessOutcome, error) {
	prompt := task.Prompt
	switch task.MockOp {
	case MockEcho:
		stdout := []byte("mock worker echo: " + prompt + "\n")
		return harnessOutcome{
			stdout:   stdout,
			exitCode: 0,
			summary:  fmt.Sprintf("mock echo of %d prompt characters", utf8.RuneCountInString(prompt)),
		}, nil
	case MockArtifact:
		content := []byte("lin mock worker report\n" + prompt + "\n")
		if _, err := writeArtifact(workDir, "artifacts/report.txt", content, "text/plain"); err != nil {
			return harnessOutcome{
				stdout:   []byte("mock worker: artifact write failed\n"),
				stderr:   []byte("mock worker: write artifact: " + err.Error() + "\n"),
				exitCode: 1,
				summary:  "mock artifact write failed",
				errText:  "artifacts: " + err.Error(),
			}, nil
		}
		stdout := []byte("mock worker artifact: " + prompt + "\n")
		return harnessOutcome{
			stdout:   stdout,
			exitCode: 0,
			summary:  fmt.Sprintf("wrote artifacts/report.txt (%d bytes)", len(content)),
		}, nil
	case MockSleep:
		time.Sleep(time.Duration(task.MockSleepMS) * time.Millisecond)
		return harnessOutcome{
			stdout:   []byte(fmt.Sprintf("mock worker slept %d ms\n", task.MockSleepMS)),
			exitCode: 0,
			summary:  fmt.Sprintf("slept %d ms", task.MockSleepMS),
		}, nil
	case MockFail:
		return harnessOutcome{
			stdout:   []byte("mock worker: failing as requested\n"),
			stderr:   []byte("mock worker: requested failure\n"),
			exitCode: 3,
			summary:  "mock failure",
			errText:  "mock op fail requested a failure",
		}, nil
	case MockEnvProbe:
		cwd, err := os.Getwd()
		if err != nil {
			cwd = "<unknown>"
		}
		homeDir, tmpDir := fakeDirs(workDir)
		probe := struct {
			Schema        string            `json:"schema"`
			Cwd           string            `json:"cwd"`
			WorkDir       string            `json:"workdir"`
			Scratch       string            `json:"scratch"`
			FakeHome      string            `json:"fake_home"`
			Temp          string            `json:"temp"`
			TokenRedacted bool              `json:"token_redacted"`
			Env           map[string]string `json:"env"`
		}{
			Schema:        "lin-worker-env-probe-v1",
			Cwd:           cwd,
			WorkDir:       workDir,
			Scratch:       ScratchPath(workDir),
			FakeHome:      homeDir,
			Temp:          tmpDir,
			TokenRedacted: true,
			Env:           redactEnv(env),
		}
		data, err := marshalIndented(probe)
		if err != nil {
			return harnessOutcome{}, fmt.Errorf("worker: encode env probe: %w", err)
		}
		if _, err := writeArtifact(workDir, "artifacts/env.json", data, "application/json"); err != nil {
			return harnessOutcome{
				stdout:   []byte("mock worker: env probe failed\n"),
				stderr:   []byte("mock worker: write artifact: " + err.Error() + "\n"),
				exitCode: 1,
				summary:  "mock env probe failed",
				errText:  "artifacts: " + err.Error(),
			}, nil
		}
		return harnessOutcome{
			stdout:   []byte("mock worker env probe\n"),
			exitCode: 0,
			summary:  "captured the worker environment with the per-task token redacted",
		}, nil
	case MockOversize:
		if task.MockBytes > task.Limits.MaxArtifactBytes {
			return harnessOutcome{
				stdout:   []byte("mock worker: oversize request refused\n"),
				stderr:   []byte("mock worker: artifact budget exceeded\n"),
				exitCode: 1,
				summary:  "mock oversize refused before writing",
				errText:  fmt.Sprintf("budget: requested artifact is %d bytes; the per-artifact budget is %d", task.MockBytes, task.Limits.MaxArtifactBytes),
			}, nil
		}
		content := bytes.Repeat([]byte("x"), int(task.MockBytes))
		if _, err := writeArtifact(workDir, "artifacts/oversize.bin", content, "application/octet-stream"); err != nil {
			return harnessOutcome{
				stdout:   []byte("mock worker: oversize write failed\n"),
				stderr:   []byte("mock worker: write artifact: " + err.Error() + "\n"),
				exitCode: 1,
				summary:  "mock oversize write failed",
				errText:  "artifacts: " + err.Error(),
			}, nil
		}
		return harnessOutcome{
			stdout:   []byte("mock worker: wrote oversize request within the budget\n"),
			exitCode: 0,
			summary:  fmt.Sprintf("wrote artifacts/oversize.bin (%d bytes)", len(content)),
		}, nil
	default:
		return harnessOutcome{}, fmt.Errorf("worker: mock op %q is not implemented", task.MockOp)
	}
}
