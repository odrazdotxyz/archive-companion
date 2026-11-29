package archive

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
)

// RestoreInput is what the caller may add to Restore.
type RestoreInput struct {
	Progress func(s Stage, done, total int64)
}

// RestoreResult says where a restored file is.
type RestoreResult struct {
	Path string
}

// maxNames is how many "(restored N)" names are tried.
const maxNames = 100

// Restore brings the item id back to where it was, or beside whatever is there
// now: it never overwrites a file. The copy in the target stays, as a backup,
// and the drive record notes the restored file once it has been read back and
// found right. While that file is still there, restoring again does nothing.
func (a *Archive) Restore(ctx context.Context, id string, in RestoreInput) (RestoreResult, error) {
	none := RestoreResult{}
	if a.src.FS.Capabilities().ReadOnly {
		return none, fmt.Errorf("archive: restore needs a writable drive: %w", odraz.ErrPermission)
	}
	rec, unlock, err := a.lockItem(ctx, id)
	if err != nil {
		return none, err
	}
	defer unlock()
	progress := func(s Stage, done, total int64) {
		if in.Progress != nil {
			in.Progress(s, done, total)
		}
	}
	if rec.Restored != nil {
		st, err := a.src.FS.Stat(ctx, rec.Restored.Path)
		switch {
		case err == nil && rec.RestoredAs(st):
			return RestoreResult{Path: rec.Restored.Path}, nil
		case err != nil && !errors.Is(err, odraz.ErrNotFound):
			return none, err
		}
	}
	dest, found, release, err := a.destination(ctx, rec)
	if err != nil {
		return none, err
	}
	defer release()
	if found == nil {
		if found, err = a.bringBack(ctx, rec, dest, progress); err != nil {
			return none, err
		}
	}
	progress(Saving, 0, 0)
	// Last look: what is noted is the file whose content was read.
	now, err := a.stillRestored(ctx, rec, dest, *found)
	if err != nil {
		return none, err
	}
	// Another device may have deleted the item meanwhile: it is not brought back.
	if _, err := a.src.FS.Stat(ctx, RecordPath(id)); err != nil {
		return none, fmt.Errorf("archive: %s is restored, but the record of the item went away: %w", dest, err)
	}
	rec.Restored = &Restored{Path: dest, Size: now.Size, ETag: now.ETag, ModTime: now.ModTime.UTC()}
	if err := a.writeNote(ctx, rec); err != nil {
		return none, fmt.Errorf("archive: %s is restored, but that could not be noted: %w", dest, err)
	}
	return RestoreResult{Path: dest}, nil
}

// versionTries is how often a restored file is read again because the server
// gave it a new version while it was being checked.
const versionTries = 3

// stillRestored returns the file at dest, whose content was read when it was as
// seen. If it is another version now, it is read again: some servers change the
// version of a file shortly after it is written.
func (a *Archive) stillRestored(ctx context.Context, rec Record, dest string, seen files.Entry) (files.Entry, error) {
	changed := func(err error) (files.Entry, error) {
		return files.Entry{}, fmt.Errorf("%w: %s changed while it was being checked: %w", ErrNotVerified, dest, errors.Join(err, ErrSourceChanged))
	}
	for try := 1; ; try++ {
		now, err := a.src.FS.Stat(ctx, dest)
		switch {
		case err != nil:
			return changed(err)
		case unchanged(seen, now):
			return now, nil
		case try == versionTries:
			return changed(nil)
		}
		sum, n, err := hashFile(ctx, a.src.FS, dest, nil)
		if err != nil || sum != rec.SHA256 || n != rec.Size {
			return changed(err)
		}
		seen = now
	}
}

// writeNote stores the drive record with its note changed.
func (a *Archive) writeNote(ctx context.Context, rec Record) error {
	data, err := rec.Marshal()
	if err != nil {
		return err
	}
	return a.src.FS.Write(ctx, RecordPath(rec.ID), bytes.NewReader(data), files.WriteOptions{Size: int64(len(data)), Overwrite: true})
}

// destination picks the path to restore to. found is set if the file is already
// at that path with the right content, as after an interrupted restore: it is the
// file as it was read. A name beside the original that something else is working
// on is passed over; release gives the chosen one up again.
func (a *Archive) destination(ctx context.Context, rec Record) (p string, found *files.Entry, release func(), err error) {
	dir, name := path.Split(rec.OriginalPath)
	ext := path.Ext(name)
	if ext == name { // ".profile" has no extension
		ext = ""
	}
	stem := strings.TrimSuffix(name, ext)
	for i := 0; i <= maxNames; i++ {
		release = func() {} // the original path is locked already
		switch i {
		case 0:
			p = rec.OriginalPath
		case 1:
			p = dir + stem + " (restored)" + ext
		default:
			p = fmt.Sprintf("%s%s (restored %d)%s", dir, stem, i, ext)
		}
		if i > 0 {
			unlock, ok := a.lockIfFree(p)
			if !ok {
				continue
			}
			release = unlock
		}
		found, ok, err := a.takes(ctx, rec, p)
		if err == nil && ok {
			return p, found, release, nil
		}
		release()
		if err != nil {
			return "", nil, nil, err
		}
	}
	return "", nil, nil, fmt.Errorf("archive: no free name beside %s: %w", rec.OriginalPath, odraz.ErrExists)
}

// takes reports whether the item can be restored to p: nothing is there, or the
// file there is the item's, which is then returned.
func (a *Archive) takes(ctx context.Context, rec Record, p string) (*files.Entry, bool, error) {
	st, err := a.src.FS.Stat(ctx, p)
	switch {
	case errors.Is(err, odraz.ErrNotFound):
		return nil, true, nil
	case err != nil:
		return nil, false, err
	case st.IsDir || st.Size != rec.Size:
		return nil, false, nil
	}
	sum, _, err := hashFile(ctx, a.src.FS, p, nil)
	if err != nil {
		return nil, false, fmt.Errorf("%w: %s: %w", ErrNotVerified, p, err)
	}
	if sum != rec.SHA256 {
		return nil, false, nil
	}
	return &st, true, nil
}

// bringBack streams the item to dest, which does not exist, and verifies it. It
// returns the file as it was before it was read back.
func (a *Archive) bringBack(ctx context.Context, rec Record, dest string, progress func(Stage, int64, int64)) (*files.Entry, error) {
	if dir := path.Dir(dest); dir != "/" {
		if err := a.src.FS.Mkdir(ctx, dir); err != nil {
			return nil, err
		}
	}
	rc, err := a.dst.FS.Read(ctx, rec.Target.Key, 0, -1)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	// remove undoes a write that succeeded: dest is this call's file then.
	remove := func() {
		c, cancel := cleanup(ctx)
		defer cancel()
		_ = a.src.FS.Delete(c, dest, false)
	}
	progress(Uploading, 0, rec.Size)
	got := sha256.New()
	err = a.src.FS.Write(ctx, dest, io.TeeReader(rc, got), files.WriteOptions{
		Size:     rec.Size,
		Progress: func(done, total int64) { progress(Uploading, done, total) },
	})
	if err != nil {
		// Nothing is removed: after a failed write there is no telling whose
		// file is at dest (not every server refuses a second writer). What may
		// be left of ours is stepped around by the next try.
		return nil, err
	}
	if hex.EncodeToString(got.Sum(nil)) != rec.SHA256 {
		remove()
		return nil, fmt.Errorf("%w: the copy in the target is not the file that was archived", ErrNotVerified)
	}
	progress(Verifying, 0, rec.Size)
	st, err := a.src.FS.Stat(ctx, dest)
	if err != nil {
		return nil, fmt.Errorf("%w: looking at %s: %w", ErrNotVerified, dest, err)
	}
	sum, n, err := hashFile(ctx, a.src.FS, dest, nil)
	if err != nil {
		// Unknown, not wrong: the file stays, and the next try checks it.
		return nil, fmt.Errorf("%w: reading back %s: %w", ErrNotVerified, dest, err)
	}
	if sum != rec.SHA256 || n != rec.Size {
		remove()
		return nil, fmt.Errorf("%w: %s was not written correctly", ErrNotVerified, dest)
	}
	return &st, nil
}
