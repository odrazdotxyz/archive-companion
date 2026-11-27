package archive

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"
)

// CheckTarget tries what archiving needs of a target: it writes a small file
// under /odraz, verifies it and removes every version of it. A target that
// passes can be written, read and purged.
func CheckTarget(ctx context.Context, fs files.FS) (err error) {
	store, ok := fs.(files.ObjectStore)
	if !ok {
		return fmt.Errorf("archive: the target cannot verify and purge objects: %w", odraz.ErrUnsupported)
	}
	if err := fs.Mkdir(ctx, targetRoot); err != nil {
		return err
	}
	p := targetRoot + "/.check-" + NewID(time.Now())
	data := []byte("odraz archive: a check of this target\n")
	defer func() {
		c, cancel := cleanup(ctx)
		defer cancel()
		if perr := store.Purge(c, p); perr != nil {
			err = errors.Join(err, fmt.Errorf("archive: the target's key cannot remove files for good: %w", perr))
		}
	}()
	check := store.NewCheck(int64(len(data)))
	if err := fs.Write(ctx, p, io.TeeReader(bytes.NewReader(data), check), files.WriteOptions{Size: int64(len(data))}); err != nil {
		return err
	}
	// As Archive does: the target's checksum, else a read-back.
	if check.Verify(ctx, p) == nil {
		return nil
	}
	sum, n, err := hashFile(ctx, fs, p, nil)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrNotVerified, err)
	}
	if sum != hashBytes(data) || n != int64(len(data)) {
		return fmt.Errorf("%w: the target did not keep what was written", ErrNotVerified)
	}
	return nil
}
