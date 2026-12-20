//go:build darwin || linux

package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/creack/pty"
)

type zshPTY struct {
	t    *testing.T
	cmd  *exec.Cmd
	file *os.File
	done chan error

	mu  sync.Mutex
	out bytes.Buffer
}

func buildWazgoPTYBinary(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	out := filepath.Join(dir, "wazgo")
	cmd := exec.Command("go", "build", "-o", out, ".")
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build wazgo: %v\n%s", err, output)
	}
	return out
}

func zshPTYEnv(home, path string) []string {
	lang := os.Getenv("LANG")
	if !strings.Contains(strings.ToUpper(lang), "UTF-8") && !strings.Contains(strings.ToUpper(lang), "UTF8") {
		lang = "en_US.UTF-8"
	}
	return []string{
		"HOME=" + home,
		"PATH=" + path,
		"LANG=" + lang,
		"TERM=xterm-256color",
		"PS1=wazgo-test> ",
		"WAZGO_OLLAMA=0",
		"OPENAI_API_KEY=",
		"ANTHROPIC_API_KEY=",
		"GEMINI_API_KEY=",
		"DEEPSEEK_API_KEY=",
		"WAZGO_LLM_API_KEY=",
	}
}

func startZshPTY(t *testing.T, home, path string) *zshPTY {
	t.Helper()
	zshPath, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("zsh is not installed")
	}
	work := t.TempDir()
	cmd := exec.Command(zshPath, "-f", "-i")
	cmd.Env = zshPTYEnv(home, path)
	cmd.Dir = work
	file, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 30, Cols: 100})
	if err != nil {
		t.Fatalf("start zsh pty: %v", err)
	}
	z := &zshPTY{t: t, cmd: cmd, file: file, done: make(chan error, 1)}
	go func() {
		buf := make([]byte, 8192)
		for {
			n, readErr := file.Read(buf)
			if n > 0 {
				z.mu.Lock()
				z.out.Write(buf[:n])
				z.mu.Unlock()
			}
			if readErr != nil {
				return
			}
		}
	}()
	go func() { z.done <- cmd.Wait() }()
	t.Cleanup(func() {
		select {
		case <-z.done:
		default:
			_ = z.cmd.Process.Kill()
		}
		_ = file.Close()
	})
	return z
}

func (z *zshPTY) write(s string) {
	z.t.Helper()
	if _, err := z.file.Write([]byte(s)); err != nil {
		z.t.Fatalf("write pty: %v", err)
	}
}

func (z *zshPTY) output() string {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.out.String()
}

func (z *zshPTY) outputLen() int {
	z.mu.Lock()
	defer z.mu.Unlock()
	return z.out.Len()
}

func (z *zshPTY) waitFor(want string, timeout time.Duration) bool {
	z.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if strings.Contains(z.output(), want) {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func (z *zshPTY) waitQuiet(quiet, timeout time.Duration) bool {
	z.t.Helper()
	deadline := time.Now().Add(timeout)
	lastLen := z.outputLen()
	lastChange := time.Now()
	for time.Now().Before(deadline) {
		if n := z.outputLen(); n != lastLen {
			lastLen = n
			lastChange = time.Now()
		}
		if time.Since(lastChange) >= quiet {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}

func (z *zshPTY) typeAndMeasure(char string) time.Duration {
	z.t.Helper()
	startLen := z.outputLen()
	start := time.Now()
	z.write(char)
	deadline := start.Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if z.outputLen() > startLen {
			return time.Since(start)
		}
		time.Sleep(5 * time.Millisecond)
	}
	return 3 * time.Second
}

func (z *zshPTY) outputSince(pos int) string {
	z.mu.Lock()
	defer z.mu.Unlock()
	if pos >= z.out.Len() {
		return ""
	}
	return z.out.String()[pos:]
}

func (z *zshPTY) plainSince(pos int) string {
	plain := stripANSIPTY(z.outputSince(pos))
	plain = strings.ReplaceAll(plain, "\r\n", "\n")
	return strings.ReplaceAll(plain, "\r", "\n")
}

func (z *zshPTY) waitExit(timeout time.Duration) error {
	z.t.Helper()
	select {
	case err := <-z.done:
		return err
	case <-time.After(timeout):
		return fmt.Errorf("timed out waiting for zsh exit")
	}
}

func stripANSIPTY(s string) string {
	re := regexp.MustCompile(`\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07]*(?:\x07|\x1b\\)`)
	return re.ReplaceAllString(s, "")
}

func shellQuotePTY(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "'\\''") + "'"
}

func writeFakeWazgo(t *testing.T, realBinary, serverBody string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "wazgo")
	script := "#!/bin/sh\n" +
		"if [ \"$1\" = complete-server ]; then\n" + serverBody + "\nfi\n" +
		"exec " + shellQuotePTY(realBinary) + " \"$@\"\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func pidAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	if err != nil && err != syscall.EPERM {
		return false
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return false
	}
	return !strings.Contains(string(out), "Z")
}

func readPidFile(t *testing.T, path string) []int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var pids []int
	for _, line := range strings.Fields(string(data)) {
		if pid, err := strconv.Atoi(line); err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func waitPidsDead(t *testing.T, pids []int, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		alive := false
		for _, pid := range pids {
			if pidAlive(pid) {
				alive = true
				break
			}
		}
		if !alive {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server processes still alive: %v", pids)
}

type miniTerm struct {
	cols, rows int
	cells      [][]rune
	x, y       int
	sx, sy     int
}

func blankRunes(n int) []rune {
	row := make([]rune, n)
	for i := range row {
		row[i] = ' '
	}
	return row
}

func newMiniTerm(cols, rows int) *miniTerm {
	m := &miniTerm{cols: cols, rows: rows, cells: make([][]rune, rows)}
	for y := range m.cells {
		m.cells[y] = blankRunes(cols)
	}
	return m
}

func (m *miniTerm) newline() {
	m.y++
	if m.y < m.rows {
		return
	}
	copy(m.cells, m.cells[1:])
	m.cells[m.rows-1] = blankRunes(m.cols)
	m.y = m.rows - 1
}

func (m *miniTerm) eraseLineFromCursor() {
	for x := m.x; x < m.cols; x++ {
		m.cells[m.y][x] = ' '
	}
}

func (m *miniTerm) eraseDisplayFromCursor() {
	m.eraseLineFromCursor()
	for y := m.y + 1; y < m.rows; y++ {
		m.cells[y] = blankRunes(m.cols)
	}
}

func atoiCSI(params string, fallback int) int {
	params = strings.TrimPrefix(strings.TrimPrefix(params, "?"), ">")
	if i := strings.IndexByte(params, ';'); i >= 0 {
		params = params[:i]
	}
	if n, err := strconv.Atoi(params); err == nil && n > 0 {
		return n
	}
	return fallback
}

func (m *miniTerm) feed(s string) {
	for i := 0; i < len(s); {
		switch s[i] {
		case '\x00', '\a':
			i++
		case '\r':
			m.x = 0
			i++
		case '\n':
			m.newline()
			i++
		case '\b':
			if m.x > 0 {
				m.x--
			}
			i++
		case '\x1b':
			if i+1 >= len(s) {
				return
			}
			switch s[i+1] {
			case '[':
				j := i + 2
				for j < len(s) && (s[j] < 0x40 || s[j] > 0x7e) {
					j++
				}
				if j >= len(s) {
					return
				}
				params, final := s[i+2:j], s[j]
				switch final {
				case 'A':
					m.y -= atoiCSI(params, 1)
					if m.y < 0 {
						m.y = 0
					}
				case 'B':
					m.y += atoiCSI(params, 1)
					if m.y >= m.rows {
						m.y = m.rows - 1
					}
				case 'C':
					m.x += atoiCSI(params, 1)
					if m.x >= m.cols {
						m.x = m.cols - 1
					}
				case 'D':
					m.x -= atoiCSI(params, 1)
					if m.x < 0 {
						m.x = 0
					}
				case 'G':
					m.x = atoiCSI(params, 1) - 1
					if m.x < 0 {
						m.x = 0
					}
				case 'H', 'f':
					parts := strings.Split(strings.TrimPrefix(params, "?"), ";")
					row, col := 1, 1
					if len(parts) > 0 {
						row, _ = strconv.Atoi(parts[0])
					}
					if len(parts) > 1 {
						col, _ = strconv.Atoi(parts[1])
					}
					m.y, m.x = max(row-1, 0), max(col-1, 0)
				case 'J':
					m.eraseDisplayFromCursor()
				case 'K':
					m.eraseLineFromCursor()
				}
				i = j + 1
			case ']':
				j := i + 2
				for j < len(s) {
					if s[j] == '\a' {
						j++
						break
					}
					if s[j] == '\x1b' && j+1 < len(s) && s[j+1] == '\\' {
						j += 2
						break
					}
					j++
				}
				i = j
			case '7':
				m.sx, m.sy = m.x, m.y
				i += 2
			case '8':
				m.x, m.y = m.sx, m.sy
				i += 2
			default:
				i += 2
			}
		default:
			r, size := utf8.DecodeRuneInString(s[i:])
			if r == utf8.RuneError && size == 1 {
				i++
				continue
			}
			if r >= 0x20 && m.x < m.cols && m.y < m.rows {
				m.cells[m.y][m.x] = r
				m.x++
				if m.x >= m.cols {
					m.x = m.cols - 1
				}
			}
			i += size
		}
	}
}

func (m *miniTerm) lines() []string {
	lines := make([]string, len(m.cells))
	for i, row := range m.cells {
		lines[i] = strings.TrimRight(string(row), " ")
	}
	return lines
}

func renderMiniTerm(output string, cols, rows int) []string {
	m := newMiniTerm(cols, rows)
	m.feed(output)
	return m.lines()
}

func assertNoZshServerJobNoise(t *testing.T, output string) {
	t.Helper()
	plain := stripANSIPTY(output)
	if strings.Contains(strings.ToLower(plain), "broken pipe") || regexp.MustCompile(`\[\d+\][^\n]*\bdone\b`).MatchString(plain) {
		t.Fatalf("unexpected server job noise:\n%s", plain)
	}
}

func activateRealServerPTY(t *testing.T, z *zshPTY) {
	t.Helper()
	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.write("echo alpha; print -r -- \"ECHO_DONE:$?\"\r")
	if !z.waitFor("ECHO_DONE:0", 3*time.Second) {
		t.Fatalf("seed command did not finish:\n%s", stripANSIPTY(z.output()))
	}
	z.write("ec")
	z.waitQuiet(250*time.Millisecond, 2*time.Second)
}

func writeServerPIDToFilePTY(t *testing.T, z *zshPTY, stateFile string) int {
	t.Helper()
	z.write("\x15")
	z.write("print -r -- \"$_WAZGO_SRV_PID\" >! " + shellQuotePTY(stateFile) + "\r")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(stateFile); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(data))); err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("server pid state missing:\n%s", stripANSIPTY(z.output()))
	return 0
}

func TestZshServerExitsAfterShellKillPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	home := t.TempDir()
	z := startZshPTY(t, home, filepath.Dir(realBinary)+":/usr/bin:/bin:/usr/sbin:/sbin")
	activateRealServerPTY(t, z)
	serverPID := writeServerPIDToFilePTY(t, z, filepath.Join(t.TempDir(), "server-pid"))

	if err := z.cmd.Process.Kill(); err != nil {
		t.Fatalf("kill zsh: %v", err)
	}
	waitPidsDead(t, []int{serverPID}, 2*time.Second)
}

func TestZshServerExitsAfterExecZshPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	home := t.TempDir()
	z := startZshPTY(t, home, filepath.Dir(realBinary)+":/usr/bin:/bin:/usr/sbin:/sbin")
	activateRealServerPTY(t, z)
	serverPID := writeServerPIDToFilePTY(t, z, filepath.Join(t.TempDir(), "server-pid"))

	z.write("exec zsh -f\r")
	waitPidsDead(t, []int{serverPID}, 2*time.Second)
	z.write("exit\r")
	_ = z.waitExit(2 * time.Second)
}

func TestZshCtrlCClearsInterruptedGhostPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	home := t.TempDir()
	z := startZshPTY(t, home, filepath.Dir(realBinary)+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.write("echo alpha; print -r -- \"ECHO_DONE:$?\"\r")
	if !z.waitFor("ECHO_DONE:0", 3*time.Second) {
		t.Fatalf("seed command did not finish:\n%s", stripANSIPTY(z.output()))
	}
	z.waitQuiet(300*time.Millisecond, 2*time.Second)

	z.write("git ch")
	findGitLine := func(lines []string) string {
		for i := len(lines) - 1; i >= 0; i-- {
			if strings.Contains(lines[i], "wazgo-test> git ch") {
				return lines[i]
			}
		}
		return ""
	}
	deadline := time.Now().Add(3 * time.Second)
	beforeLine := ""
	for time.Now().Before(deadline) {
		beforeLine = findGitLine(renderMiniTerm(z.output(), 100, 30))
		if strings.Contains(beforeLine, "git checkout") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(beforeLine, "git checkout") {
		t.Fatalf("test did not start with visible ghost text; line %q\nall:\n%s", beforeLine, strings.Join(renderMiniTerm(z.output(), 100, 30), "\n"))
	}

	z.write("\x03")
	deadline = time.Now().Add(3 * time.Second)
	afterLine := beforeLine
	for time.Now().Before(deadline) {
		afterLine = findGitLine(renderMiniTerm(z.output(), 100, 30))
		if strings.Contains(afterLine, "git ch") && !strings.Contains(afterLine, "checkout") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if strings.Contains(afterLine, "checkout") || !strings.Contains(afterLine, "git ch") {
		t.Fatalf("Ctrl+C left ghost text on interrupted line; line %q\nall:\n%s", afterLine, strings.Join(renderMiniTerm(z.output(), 100, 30), "\n"))
	}
}

func TestZshPersistentServerPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	home := t.TempDir()
	z := startZshPTY(t, home, filepath.Dir(realBinary)+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("coproc cat\r")
	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.write("echo alpha; print -r -- \"ECHO_DONE:$?\"\r")
	if !z.waitFor("ECHO_DONE:0", 3*time.Second) {
		t.Fatalf("seed command did not finish:\n%s", stripANSIPTY(z.output()))
	}
	if !z.waitQuiet(250*time.Millisecond, 2*time.Second) {
		t.Fatal("zsh did not become quiet")
	}

	beforeTab := z.outputLen()
	z.write("git che")
	time.Sleep(150 * time.Millisecond)
	z.write("\t")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		chunk := z.plainSince(beforeTab)
		if strings.Contains(chunk, "checkout") && strings.Contains(chunk, "Switch branches") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if chunk := z.plainSince(beforeTab); !strings.Contains(chunk, "checkout") || !strings.Contains(chunk, "Switch branches") {
		t.Fatalf("server completion popup did not appear:\n%s", chunk)
	}

	z.write("\x1b")
	time.Sleep(150 * time.Millisecond)
	z.write("\x15")
	z.write("print -p roundtrip123; read -r rt <&p; print -r -- \"RT:$rt\"\r")
	if !z.waitFor("RT:roundtrip123", 3*time.Second) {
		t.Fatalf("user coproc did not round-trip:\n%s", stripANSIPTY(z.output()))
	}
	z.waitQuiet(200*time.Millisecond, 2*time.Second)
	z.write("print -r -- \"SRV\"\"PID:$_WAZGO_SRV_PID:IN:$_WAZGO_SRV_IN\"\r")
	if !z.waitFor("SRVPID:", 2*time.Second) {
		t.Fatal("server state marker missing")
	}
	re := regexp.MustCompile(`SRVPID:(\d+):IN:(\d+)`)
	match := re.FindStringSubmatch(z.output())
	if len(match) != 3 {
		t.Fatalf("persistent server was not active:\n%s", stripANSIPTY(z.output()))
	}
	serverPID, _ := strconv.Atoi(match[1])
	pgidOut, err := exec.Command("ps", "-o", "pgid=", "-p", match[1]).Output()
	if err != nil || strings.TrimSpace(string(pgidOut)) != match[1] {
		t.Fatalf("complete-server is not its own process group leader: pgid %q err %v", strings.TrimSpace(string(pgidOut)), err)
	}

	assertNoZshServerJobNoise(t, z.output())

	z.write("kill %1 2>/dev/null; exit\r")
	if err := z.waitExit(2 * time.Second); err != nil {
		z.write("exit\r")
		if err := z.waitExit(2 * time.Second); err != nil {
			t.Fatalf("zsh did not exit cleanly: %v", err)
		}
	}
	waitPidsDead(t, []int{serverPID}, 2*time.Second)
}

func TestZshDeadServerFallsBackPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	fakeDir := writeFakeWazgo(t, realBinary, "exit 0")
	home := t.TempDir()
	z := startZshPTY(t, home, fakeDir+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.write("echo alpha; print -r -- \"ECHO_DONE:$?\"\r")
	if !z.waitFor("ECHO_DONE:0", 3*time.Second) {
		t.Fatalf("seed command did not finish:\n%s", stripANSIPTY(z.output()))
	}
	z.waitQuiet(300*time.Millisecond, 2*time.Second)

	beforeGhost := z.outputLen()
	for _, char := range []string{"e", "c"} {
		if elapsed := z.typeAndMeasure(char); elapsed > 800*time.Millisecond {
			t.Fatalf("keystroke %q blocked for %v with dead server", char, elapsed)
		}
	}
	z.write("\x05")
	z.write("\r")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(z.plainSince(beforeGhost), "\nalpha\n") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(z.plainSince(beforeGhost), "\nalpha\n") {
		t.Fatalf("Ctrl+E did not accept fallback ghost text:\n%s", z.plainSince(beforeGhost))
	}

	z.write("\x15")
	beforeTab := z.outputLen()
	z.write("git che")
	time.Sleep(150 * time.Millisecond)
	z.write("\t")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(z.plainSince(beforeTab), "checkout") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(z.plainSince(beforeTab), "checkout") {
		t.Fatalf("fallback Tab completion missing:\n%s", z.plainSince(beforeTab))
	}
	assertNoZshServerJobNoise(t, z.output())
}

func TestZshServerRetriesAfterBackoffPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "hung-pids")
	healthyFile := filepath.Join(tmp, "healthy")
	serverBody := "if [ -f " + shellQuotePTY(healthyFile) + " ]; then\n" +
		"exec " + shellQuotePTY(realBinary) + " complete-server --shell zsh\n" +
		"fi\n" +
		"echo $$ >> " + shellQuotePTY(pidFile) + "\n" +
		"exec sh -c 'while read x; do :; done; exec sleep 1000'"
	fakeDir := writeFakeWazgo(t, realBinary, serverBody)
	home := t.TempDir()
	z := startZshPTY(t, home, fakeDir+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.write("echo alpha; print -r -- \"ECHO_DONE:$?\"\r")
	if !z.waitFor("ECHO_DONE:0", 4*time.Second) {
		t.Fatalf("seed command did not finish:\n%s", stripANSIPTY(z.output()))
	}
	z.waitQuiet(350*time.Millisecond, 2*time.Second)
	if len(readPidFile(t, pidFile)) == 0 {
		t.Fatal("hung fake server never started")
	}

	if err := os.WriteFile(healthyFile, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	time.Sleep(5100 * time.Millisecond)
	z.write("ec")
	z.waitQuiet(250*time.Millisecond, 2*time.Second)
	z.write("\x15")
	z.waitQuiet(200*time.Millisecond, 2*time.Second)
	stateFile := filepath.Join(tmp, "server-state")
	z.write("print -r -- \"$_WAZGO_SRV_READY $_WAZGO_SRV_PID\" >! " + shellQuotePTY(stateFile) + "\r")
	deadline := time.Now().Add(3 * time.Second)
	serverPID := 0
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(stateFile); err == nil {
			fields := strings.Fields(string(data))
			if len(fields) == 2 && fields[0] == "1" {
				serverPID, _ = strconv.Atoi(fields[1])
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	if serverPID == 0 {
		t.Fatalf("server did not recover after backoff:\n%s", stripANSIPTY(z.output()))
	}
	z.write("exit\r")
	if err := z.waitExit(2 * time.Second); err != nil {
		t.Fatalf("zsh did not exit cleanly: %v", err)
	}
	waitPidsDead(t, append(readPidFile(t, pidFile), serverPID), 2*time.Second)
}

func TestZshTimeoutKillsGeneratorProcessGroupPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	tmp := t.TempDir()
	pidFile := filepath.Join(tmp, "docker-pids")
	dockerDir := filepath.Join(tmp, "bin")
	if err := os.MkdirAll(dockerDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dockerScript := "#!/bin/sh\necho $$ >> " + shellQuotePTY(pidFile) + "\nexec sleep 1000\n"
	if err := os.WriteFile(filepath.Join(dockerDir, "docker"), []byte(dockerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	z := startZshPTY(t, home, dockerDir+":"+filepath.Dir(realBinary)+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.write("docker run \x20")
	time.Sleep(150 * time.Millisecond)
	z.write("\t")

	deadline := time.Now().Add(2 * time.Second)
	var pids []int
	for time.Now().Before(deadline) {
		if pids = readPidFile(t, pidFile); len(pids) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if len(pids) == 0 {
		t.Fatalf("docker generator never started:\n%s", stripANSIPTY(z.output()))
	}
	// The server-side lookup is stopped by the shell deadline. The fallback
	// short command may start one more lookup, but its own command timeout
	// also has to reap that child rather than leaving it behind.
	time.Sleep(2100 * time.Millisecond)
	pids = readPidFile(t, pidFile)
	waitPidsDead(t, pids, 2*time.Second)
	assertNoZshServerJobNoise(t, z.output())
}

func TestZshPartialReplyDoesNotFreezePTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	pidFile := filepath.Join(t.TempDir(), "server-pids")
	fakeDir := writeFakeWazgo(t, realBinary, "echo $$ >> "+shellQuotePTY(pidFile)+"\nexec sh -c 'while IFS= read -r x; do printf partial; exec sleep 1000; done'")
	home := t.TempDir()
	z := startZshPTY(t, home, fakeDir+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.write("echo alpha; print -r -- \"ECHO_DONE:$?\"\r")
	if !z.waitFor("ECHO_DONE:0", 4*time.Second) {
		t.Fatalf("seed command did not finish:\n%s", stripANSIPTY(z.output()))
	}
	z.waitQuiet(350*time.Millisecond, 2*time.Second)

	for _, char := range []string{"e", "c", "x"} {
		if elapsed := z.typeAndMeasure(char); elapsed > 800*time.Millisecond {
			t.Fatalf("keystroke %q blocked for %v after partial server reply", char, elapsed)
		}
	}
	pids := readPidFile(t, pidFile)
	if len(pids) == 0 {
		t.Fatal("partial-reply fake server never started")
	}
	waitPidsDead(t, pids, 2*time.Second)
	assertNoZshServerJobNoise(t, z.output())
}

func TestZshHungServerBacksOffAndCleansUpPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	pidFile := filepath.Join(t.TempDir(), "server-pids")
	fakeDir := writeFakeWazgo(t, realBinary, "echo $$ >> "+shellQuotePTY(pidFile)+"\nexec sh -c 'while read x; do :; done; exec sleep 1000'")
	home := t.TempDir()
	z := startZshPTY(t, home, fakeDir+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.write("echo alpha; print -r -- \"ECHO_DONE:$?\"\r")
	if !z.waitFor("ECHO_DONE:0", 4*time.Second) {
		t.Fatalf("seed command did not finish:\n%s", stripANSIPTY(z.output()))
	}
	z.waitQuiet(350*time.Millisecond, 2*time.Second)

	for _, char := range []string{"e", "c", "x"} {
		if elapsed := z.typeAndMeasure(char); elapsed > 800*time.Millisecond {
			t.Fatalf("keystroke %q blocked for %v while server was hung", char, elapsed)
		}
	}
	z.write("\x15")
	beforeAccept := z.outputLen()
	z.write("ec")
	time.Sleep(150 * time.Millisecond)
	z.write("\x05")
	z.write("\r")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(z.plainSince(beforeAccept), "\nalpha\n") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(z.plainSince(beforeAccept), "\nalpha\n") {
		t.Fatalf("Ctrl+E did not accept fallback ghost text with hung server:\n%s", z.plainSince(beforeAccept))
	}

	pids := readPidFile(t, pidFile)
	if len(pids) == 0 {
		t.Fatal("fake complete-server never started")
	}
	if len(pids) > 2 {
		t.Fatalf("server restarted too many times before backoff: %v", pids)
	}
	waitPidsDead(t, pids, 2*time.Second)

	z.write("\x15")
	beforeTab := z.outputLen()
	z.write("git che")
	time.Sleep(150 * time.Millisecond)
	z.write("\t")
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(z.plainSince(beforeTab), "checkout") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.Contains(z.plainSince(beforeTab), "checkout") {
		t.Fatalf("fallback Tab completion missing with hung server:\n%s", z.plainSince(beforeTab))
	}
	assertNoZshServerJobNoise(t, z.output())
}

func TestZshPopupPreservesHighlightsWithSyntaxHighlighterPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	home := t.TempDir()
	z := startZshPTY(t, home, filepath.Dir(realBinary)+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("export WAZGO_ZSH_POPUP_THEME=light\r")
	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	// Simulate zsh-syntax-highlighting <=0.7.x loaded AFTER wazgo: it wraps
	// wazgo's widgets and unconditionally resets region_highlight=().
	z.write(`_zsh_highlight() { region_highlight=(); (( ${#BUFFER} >= 3 )) && region_highlight+=("0 3 fg=green"); }; ` +
		`for w in _wazgo_menu_open _wazgo_menu_down _wazgo_menu_up _wazgo_self_insert; do ` +
		`zle -A "$w" "orig-$w"; eval "_zsyh_$w() { zle orig-$w \"\$@\" && _zsh_highlight }"; zle -N "$w" "_zsyh_$w"; ` +
		`done; print -r -- "ZSYH:0"` + "\r")
	if !z.waitFor("ZSYH:0", 3*time.Second) {
		t.Fatalf("fake syntax highlighter setup failed:\n%s", stripANSIPTY(z.output()))
	}
	z.waitQuiet(250*time.Millisecond, 2*time.Second)

	beforeTab := z.outputLen()
	z.write("git che")
	time.Sleep(200 * time.Millisecond)
	z.write("\t")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(z.plainSince(beforeTab), "checkout") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	z.waitQuiet(200*time.Millisecond, 2*time.Second)

	tabRaw := z.outputSince(beforeTab)
	if !strings.Contains(tabRaw, "▌") {
		t.Fatalf("popup missing left selection accent bar:\n%s", stripANSIPTY(tabRaw))
	}
	if !strings.Contains(tabRaw, "\x1b[48;5;153m") {
		t.Fatalf("popup selection background color was wiped by syntax highlighter:\n%q", tabRaw)
	}
	if !strings.Contains(tabRaw, "\x1b[48;5;255m") {
		t.Fatalf("popup card background color was wiped by syntax highlighter:\n%q", tabRaw)
	}
	// Verify inline ghost preview on prompt line shows `git checkout`.
	lines := renderMiniTerm(z.output(), 100, 30)
	foundCheckout := false
	for _, line := range lines {
		if strings.Contains(line, "wazgo-test> git checkout") {
			foundCheckout = true
			break
		}
	}
	if !foundCheckout {
		t.Fatalf("expected inline ghost preview 'git checkout' on prompt line, got:\n%s", strings.Join(lines, "\n"))
	}

	// Move down to cherry-pick and verify highlight + inline preview both update and survive.
	beforeDown := z.outputLen()
	z.write("\x1b[B")
	z.waitQuiet(250*time.Millisecond, 2*time.Second)
	downRaw := z.outputSince(beforeDown)
	if !strings.Contains(downRaw, "\x1b[48;5;153m") {
		t.Fatalf("selection highlight missing after Down with syntax highlighter:\n%q", downRaw)
	}
	lines = renderMiniTerm(z.output(), 100, 30)
	foundCherryPick := false
	for _, line := range lines {
		if strings.Contains(line, "wazgo-test> git cherry-pick") {
			foundCherryPick = true
			break
		}
	}
	if !foundCherryPick {
		t.Fatalf("expected inline ghost preview to update to 'git cherry-pick', got:\n%s", strings.Join(lines, "\n"))
	}
}

func TestZshPopupDark256ColorContrastPTY(t *testing.T) {
	realBinary := buildWazgoPTYBinary(t)
	home := t.TempDir()
	z := startZshPTY(t, home, filepath.Dir(realBinary)+":/usr/bin:/bin:/usr/sbin:/sbin")

	z.write("unset COLORTERM; export WAZGO_ZSH_POPUP_THEME=dark\r")
	z.write("eval \"$(wazgo init zsh)\"; print -r -- \"INIT:$?\"\r")
	if !z.waitFor("INIT:0", 3*time.Second) {
		t.Fatalf("init did not succeed:\n%s", stripANSIPTY(z.output()))
	}
	z.waitQuiet(250*time.Millisecond, 2*time.Second)

	beforeTab := z.outputLen()
	z.write("git che")
	time.Sleep(150 * time.Millisecond)
	z.write("\t")
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(z.plainSince(beforeTab), "checkout") {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	z.waitQuiet(200*time.Millisecond, 2*time.Second)

	tabRaw := z.outputSince(beforeTab)
	if !strings.Contains(tabRaw, "\x1b[48;5;24m") || !strings.Contains(tabRaw, "\x1b[48;5;235m") {
		t.Fatalf("expected distinct dark 256-color selection (24) and card (235) backgrounds, got:\n%q", tabRaw)
	}
}
