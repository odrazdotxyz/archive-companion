package archive

import (
	"context"
	"errors"
	"fmt"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
)

// DeleteInput is what the caller may add to Delete.
type DeleteInput struct {
	// KeepsFile says the user was told that a restored file stays on the drive:
	// if it is not there, nothing is deleted and the error is ErrFileGone.
	KeepsFile bool
}

// Delete removes an archived item for good: every version of its original in the
// target, then its records and thumbnails. A restored file on the drive is never
// touched. After a failure it can be run again.
func (a *Archive) Delete(ctx context.Context, id string, in DeleteInput) error {
	if err := a.writable(); err != nil {
		return err
	}
	rec, unlock, err := a.lockItem(ctx, id)
	if errors.Is(err, odraz.ErrNotFound) {
		// Already removed; at most the thumbnail is left over.
		_ = a.src.FS.Delete(ctx, ThumbPath(id), false)
		return nil
	}
	if err != nil {
		return err
	}
	defer unlock()
	if in.KeepsFile {
		if err := a.fileStays(ctx, rec); err != nil {
			return err
		}
	}
	if err := a.purgeCopy(ctx, rec); err != nil {
		return fmt.Errorf("archive: delete %s: %w", id, err)
	}
	return a.removeDriveRecord(ctx, id)
}

// fileStays checks that the restored file of rec is on the drive.
func (a *Archive) fileStays(ctx context.Context, rec Record) error {
	if rec.Restored == nil {
		return ErrFileGone
	}
	st, err := a.src.FS.Stat(ctx, rec.Restored.Path)
	switch {
	case errors.Is(err, odraz.ErrNotFound):
		return ErrFileGone
	case err != nil:
		return fmt.Errorf("archive: delete %s: looking for the file: %w", rec.ID, err)
	case !rec.RestoredAs(st):
		return ErrFileGone
	}
	return nil
}

// purgeCopy removes everything the target holds of an item. The record there
// goes last, so a half-removed item is still known to it.
func (a *Archive) purgeCopy(ctx context.Context, rec Record) error {
	if err := a.store.Purge(ctx, rec.Target.Key); err != nil {
		return err
	}
	// A folder someone put something else into stays.
	if err := a.store.Purge(ctx, itemFolder(a.src.DriveKey, rec.ID)); err != nil && !errors.Is(err, odraz.ErrNotEmpty) {
		return err
	}
	if err := a.store.Purge(ctx, BucketThumbPath(a.src.DriveKey, rec.ID)); err != nil {
		return err
	}
	return a.store.Purge(ctx, BucketRecordPath(a.src.DriveKey, rec.ID))
}
