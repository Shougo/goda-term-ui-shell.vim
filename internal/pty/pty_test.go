package pty

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// terminalUsers tells, for the terminal name of a start that failed
// (startFailed, while it is open), the processes that may hold it: those
// with it as their terminal, this test and its children (zombies too), and
// any zombie (ps); and those that have it open (lsof). A failure seen only
// now and then on macOS (EBADF, EPERM) is thought to come from another
// session that still has a terminal of the same name.
func terminalUsers(name string) string {
	if runtime.GOOS == "windows" {
		return ""
	}
	// The column of ps: "s000" for /dev/ttys000 (macOS), "pts/0" (Linux).
	base := filepath.Base(name)
	cols := []string{base, strings.TrimPrefix(base, "tty"), strings.TrimPrefix(name, "/dev/")}
	self := strconv.Itoa(os.Getpid())
	var b strings.Builder
	b.WriteString("\nps (the terminal " + name + ", this test " + self + " and its children, zombies):\n")
	out, _ := exec.Command("ps", "-A", "-o", "pid,ppid,pgid,sess,stat,tty,command").CombinedOutput()
	for i, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if i == 0 || len(f) > 5 && (slices.Contains(cols, f[5]) || f[0] == self || f[1] == self || strings.Contains(f[4], "Z")) {
			b.WriteString(line + "\n")
		}
	}
	if lsof, err := exec.LookPath("lsof"); err == nil {
		out, _ := exec.Command(lsof, name).CombinedOutput()
		b.WriteString("lsof " + name + ":\n" + string(out))
	}
	return b.String()
}

func sh(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("no sh")
	}
	p, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	return p
}

func readAll(t *testing.T, p *Pty) string {
	t.Helper()
	done := make(chan string, 1)
	go func() {
		b, _ := io.ReadAll(p)
		done <- string(b)
	}()
	select {
	case s := <-done:
		return s
	case <-time.After(10 * time.Second):
		t.Fatal("timed out")
	}
	return ""
}

func TestOutputAndExit(t *testing.T) {
	p, err := Start(sh(t), Options{Args: []string{"-c", "echo hello; exit 3"}, Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if out := readAll(t, p); !strings.Contains(out, "hello") {
		t.Errorf("output %q", out)
	}
	if code := p.Wait(); code != 3 {
		t.Errorf("exit %d", code)
	}
}

func TestTerminal(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("no pseudo terminal")
	}
	// A terminal of the size given, and input from it.
	p, err := Start(sh(t), Options{
		Args: []string{"-c", "test -t 0 && test -t 1 && stty size; read x; echo got $x"},
		Env:  os.Environ(), Rows: 30, Cols: 100, Dir: os.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if _, err := p.Write([]byte("abc\n")); err != nil {
		t.Fatal(err)
	}
	out := readAll(t, p)
	if !strings.Contains(out, "30 100") || !strings.Contains(out, "got abc") {
		t.Errorf("output %q", out)
	}
	if p.Wait() != 0 {
		t.Error("exit")
	}
}

func TestClose(t *testing.T) {
	p, err := Start(sh(t), Options{Args: []string{"-c", "sleep 30"}, Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	p.Close()
	p.Wait()
	if time.Since(start) > 5*time.Second {
		t.Error("not ended")
	}
}

func TestInterrupt(t *testing.T) {
	p, err := Start(sh(t), Options{Args: []string{"-c", "sleep 30"}, Env: os.Environ()})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	time.Sleep(100 * time.Millisecond)
	if err := p.Interrupt(); err != nil {
		t.Fatal(err)
	}
	done := make(chan int, 1)
	go func() { done <- p.Wait() }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("not interrupted")
	}
}
