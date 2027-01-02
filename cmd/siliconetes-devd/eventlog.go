package main

import (
	"fmt"
	"io"
	"os"
	"sync"
	"time"
)

// eventLog writes one line per event: "<RFC3339Nano UTC> <source> <event> key=value ...".
// The timing command parses these lines.
type eventLog struct {
	mu     sync.Mutex
	source string
	w      io.Writer
}

func newEventLog(source, path string) (*eventLog, error) {
	l := &eventLog{source: source, w: os.Stdout}
	if path != "" {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return nil, err
		}
		l.w = io.MultiWriter(os.Stdout, f)
	}
	return l, nil
}

func (l *eventLog) Printf(format string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(l.w, "%s %s %s\n", time.Now().UTC().Format("2006-01-02T15:04:05.000000Z"), l.source,
		fmt.Sprintf(format, a...))
}
