package engine

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// engineBase 是三个外部引擎共用的执行器。
type engineBase struct {
	bin      string
	timeout  time.Duration
	extraEnv []string
}

type runSpec struct {
	args          []string
	password      string
	onProgress    func(Progress)
	captureFull   bool
	discardStdout bool
	dir           string
}

type runResult struct {
	stdout    string
	stderr    string
	exitCode  int
	cancelled bool
	timedOut  bool
	elapsed   time.Duration
}

// output 合并两个流供错误归因使用；正常结果优先读 stdout。
func (r runResult) output() string {
	if r.stdout == "" {
		return r.stderr
	}
	if r.stderr == "" {
		return r.stdout
	}
	return r.stdout + "\n" + r.stderr
}

func (b engineBase) ready() error {
	if strings.TrimSpace(b.bin) == "" {
		return engineMissing()
	}
	st, err := os.Stat(b.bin)
	if err != nil || st.IsDir() {
		return engineMissing()
	}
	return nil
}

func (b engineBase) run(ctx context.Context, spec runSpec) (runResult, error) {
	if err := b.ready(); err != nil {
		return runResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return runResult{cancelled: true}, apperrCancelled()
	}
	timeout := b.timeout
	if timeout <= 0 {
		timeout = 6 * time.Hour
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.Command(b.bin, spec.args...)
	cmd.Dir = spec.dir
	cmd.Env = cleanEnv(b.extraEnv)
	configureProcess(cmd)

	out := newOutputWriter(256<<10, spec.captureFull, spec.onProgress)
	errOut := newOutputWriter(256<<10, spec.captureFull, nil)
	if spec.discardStdout {
		cmd.Stdout = nilWriter{}
	} else {
		cmd.Stdout = out
	}
	cmd.Stderr = errOut

	if spec.password != "" {
		stdin, err := cmd.StdinPipe()
		if err != nil {
			return runResult{}, apperrFailed("无法创建引擎输入管道", err)
		}
		go func() {
			_, _ = stdin.Write([]byte(spec.password + "\n"))
			_ = stdin.Close()
		}()
	}

	start := time.Now()
	if err := cmd.Start(); err != nil {
		return runResult{}, apperrFailed("无法启动解压引擎", err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	var waitErr error
	select {
	case waitErr = <-done:
	case <-runCtx.Done():
		terminateProcess(cmd)
		select {
		case waitErr = <-done:
		case <-time.After(3 * time.Second):
			forceKillProcess(cmd)
			waitErr = <-done
		}
	}
	elapsed := time.Since(start)

	res := runResult{elapsed: elapsed, stdout: out.String(), stderr: errOut.String()}
	if cmd.ProcessState != nil {
		res.exitCode = cmd.ProcessState.ExitCode()
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		res.timedOut = true
	} else if errors.Is(runCtx.Err(), context.Canceled) {
		res.cancelled = true
	}
	if waitErr != nil && res.exitCode == 0 {
		res.exitCode = -1
	}
	return res, nil
}

var percentRe = regexp.MustCompile("^[ \t]*([0-9]{1,3})%")

// outputWriter 同时做三件事：保留诊断尾部（或完整输出）、按行解析 -bsp1
// 百分比、把最后一行回给进度回调。stdout 与 stderr 各用一个 writer；stderr
// 不接进度回调，避免错误提示混进百分比。
type outputWriter struct {
	mu       sync.Mutex
	limit    int
	full     bool
	buf      bytes.Buffer
	partial  []byte
	progress func(Progress)
}

func newOutputWriter(limit int, full bool, progress func(Progress)) *outputWriter {
	return &outputWriter{limit: limit, full: full, progress: progress}
}

func (w *outputWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.full {
		_, _ = w.buf.Write(p)
	} else {
		_, _ = w.buf.Write(p)
		if w.buf.Len() > w.limit {
			b := w.buf.Bytes()
			trimmed := append([]byte(nil), b[len(b)-w.limit:]...)
			w.buf.Reset()
			_, _ = w.buf.Write(trimmed)
		}
	}
	for _, c := range p {
		if c == '\n' || c == '\r' {
			w.emitLocked(w.partial)
			w.partial = w.partial[:0]
			continue
		}
		w.partial = append(w.partial, c)
		if len(w.partial) > 64<<10 {
			w.partial = w.partial[:0]
		}
	}
	return len(p), nil
}

func (w *outputWriter) emitLocked(line []byte) {
	if w.progress == nil || len(line) == 0 {
		return
	}
	s := strings.TrimSpace(string(line))
	if s == "" {
		return
	}
	if m := percentRe.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		if n > 100 {
			n = 100
		}
		w.progress(Progress{Percent: float64(n), Line: s})
		return
	}
	// 文件名行不带百分比，只更新文字，避免前端把 0% 当成真实进度。
	w.progress(Progress{Percent: -1, Line: s})
}

func (w *outputWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

type nilWriter struct{}

func (nilWriter) Write(p []byte) (int, error) { return len(p), nil }

// cleanEnv 只保留引擎运行必需的环境变量，并按 SPEC §5.3 固定 locale。
func cleanEnv(extra []string) []string {
	allow := map[string]bool{
		"PATH": true, "HOME": true, "TMPDIR": true, "TEMP": true, "TMP": true,
		"SYSTEMROOT": true, "WINDIR": true, "SystemRoot": true,
	}
	var out []string
	for _, kv := range os.Environ() {
		k := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			k = kv[:i]
		}
		if allow[k] && k != "LANG" && k != "LC_ALL" {
			out = append(out, kv)
		}
	}
	out = append(out, "LANG=C", "LC_ALL=C")
	out = append(out, extra...)
	return out
}

func engineMissing() error {
	return apperrEngineMissing()
}
