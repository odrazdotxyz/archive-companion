package archive

import (
	"context"
	"sync"
)

// Operations on one file of one drive take turns, across every Archive value of
// the process: Archive, Restore and Delete decide from the same record whether
// the file or its copy may go, and doing so at once can remove both.
var locks = struct {
	sync.Mutex
	held map[string]*pathLock
}{held: map[string]*pathLock{}}

type pathLock struct {
	free  chan struct{} // holds one value while nobody has the lock
	users int
}

// lockID takes the item's own lock. A restored file may be at another path than
// the original, so a path lock alone does not keep an item's operations apart.
// It is taken after a path lock, never before one, and no path begins like it.
func (a *Archive) lockID(ctx context.Context, id string) (unlock func(), err error) {
	return a.lock(ctx, "\x01"+id)
}

// lock waits for the file at path of the drive and returns how to release it.
func (a *Archive) lock(ctx context.Context, path string) (unlock func(), err error) {
	l, release, drop := a.fileLock(path)
	select {
	case <-l.free:
		return release, nil
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
}

// lockIfFree is lock without waiting: for a second path, taken while an item's
// lock is held, where waiting could deadlock.
func (a *Archive) lockIfFree(path string) (unlock func(), ok bool) {
	l, release, drop := a.fileLock(path)
	select {
	case <-l.free:
		return release, true
	default:
		drop()
		return nil, false
	}
}

// fileLock is the lock of path, how to release it once taken, and how to stop
// waiting for it.
func (a *Archive) fileLock(path string) (l *pathLock, release, drop func()) {
	key := a.src.DriveKey + "\x00" + path
	locks.Lock()
	l = locks.held[key]
	if l == nil {
		l = &pathLock{free: make(chan struct{}, 1)}
		l.free <- struct{}{}
		locks.held[key] = l
	}
	l.users++
	locks.Unlock()
	drop = func() {
		locks.Lock()
		if l.users--; l.users == 0 {
			delete(locks.held, key)
		}
		locks.Unlock()
	}
	return l, func() { l.free <- struct{}{}; drop() }, drop
}
