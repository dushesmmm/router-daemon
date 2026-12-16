package engine

import (
	"bytes"
	"os/exec"
	"sync"
	"time"
)

// proc – дочерний процесс движка с захватом вывода.
type proc struct {
	cmd  *exec.Cmd
	mu   sync.Mutex
	out  bytes.Buffer
	done chan struct{}
}

type lockedWriter struct{ p *proc }

func (w lockedWriter) Write(b []byte) (int, error) {
	w.p.mu.Lock()
	defer w.p.mu.Unlock()
	if w.p.out.Len() < 64<<10 {
		w.p.out.Write(b)
	}
	return len(b), nil
}

func startProc(dir, bin string, args []string) (*proc, error) {
	p := &proc{done: make(chan struct{})}
	p.cmd = exec.Command(bin, args...)
	p.cmd.Dir = dir
	p.cmd.Stdout = lockedWriter{p}
	p.cmd.Stderr = lockedWriter{p}
	hideWindow(p.cmd)
	if err := p.cmd.Start(); err != nil {
		return nil, err
	}
	go func() {
		_ = p.cmd.Wait()
		close(p.done)
	}()
	// дать движку подняться и проверить, что он не упал сразу
	select {
	case <-p.done:
	case <-time.After(600 * time.Millisecond):
	}
	return p, nil
}

func (p *proc) Alive() bool {
	select {
	case <-p.done:
		return false
	default:
		return true
	}
}

func (p *proc) Log() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return tail(p.out.String(), 2000)
}

func (p *proc) Stop() {
	if p.Alive() {
		_ = p.cmd.Process.Kill()
		select {
		case <-p.done:
		case <-time.After(3 * time.Second):
		}
	}
}
