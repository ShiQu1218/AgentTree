package plugin

import "sync"

// Logs retains the last 200 lines per node in memory.
type Logs struct {
	mu    sync.Mutex
	lines map[string][]string
}

func (l *Logs) Add(id, line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.lines == nil {
		l.lines = map[string][]string{}
	}
	lines := append(l.lines[id], line)
	if len(lines) > 200 {
		lines = lines[len(lines)-200:]
	}
	l.lines[id] = lines
}

func (l *Logs) Lines(id string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string{}, l.lines[id]...)
}

func (l *Logs) Remove(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.lines, id)
}
