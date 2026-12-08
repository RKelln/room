package main

import (
	"os"
	"sync"
)

// cappedLog appends to a file and starts it again (keeping one old copy) when
// it passes the limit, however long the process runs.
type cappedLog struct {
	mu    sync.Mutex
	path  string
	limit int64
	f     *os.File
	size  int64
}

func openCapped(path string, limit int64) (*cappedLog, error) {
	l := &cappedLog{path: path, limit: limit}
	return l, l.open()
}

func (l *cappedLog) open() error {
	f, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, fi.Size()
	return nil
}

func (l *cappedLog) Write(b []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.size > l.limit {
		l.f.Close()
		os.Rename(l.path, l.path+".old")
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(b)
	l.size += int64(n)
	return n, err
}

func (l *cappedLog) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.f.Close()
}
