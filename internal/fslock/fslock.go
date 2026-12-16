// Package fslock coordinates SQLite file mutations with git snapshots.
//
// SQLite writes take a shared lock on the bucket root for the duration of the
// transaction, while history commits take an exclusive lock before staging
// files. That prevents a periodic git snapshot from capturing a SQLite file
// mid-transaction (journal/WAL state included).
package fslock

import (
	"path/filepath"
	"sync"
)

var (
	mu    sync.Mutex
	locks = map[string]*sync.RWMutex{}
)

func lockFor(root string) *sync.RWMutex {
	key := filepath.Clean(root)
	mu.Lock()
	defer mu.Unlock()
	l := locks[key]
	if l == nil {
		l = &sync.RWMutex{}
		locks[key] = l
	}
	return l
}

// RLock acquires a shared lock on root and returns its unlock function.
func RLock(root string) func() {
	l := lockFor(root)
	l.RLock()
	return l.RUnlock
}

// Lock acquires an exclusive lock on root and returns its unlock function.
func Lock(root string) func() {
	l := lockFor(root)
	l.Lock()
	return l.Unlock
}
