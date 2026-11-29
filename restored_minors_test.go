package archive_test

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/odrazdotxyz/odraz-go-sdk/files"

	archive "github.com/odrazdotxyz/archive-companion"
)

// A note can match a file that does not hold the item: only the content says so.
func TestDeleteToldTheFileStaysReadsIt(t *testing.T) {
	r, rec := restored(t)
	// Another file of the same size, which the record is made to describe.
	other := bytes.Repeat([]byte{'x'}, len(r.photo))
	r.src.Put("/other.png", other)
	st, err := r.src.Stat(ctx, "/other.png")
	if err != nil {
		t.Fatal(err)
	}
	rec.Restored = &archive.Restored{Path: "/other.png", Size: st.Size, ETag: st.ETag, ModTime: st.ModTime}
	data, err := rec.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	r.src.Put(archive.RecordPath(rec.ID), data)
	before := left(r)
	err = r.a.Delete(ctx, rec.ID, archive.DeleteInput{KeepsFile: true})
	if !errors.Is(err, archive.ErrFileGone) || !slices.Equal(before, left(r)) {
		t.Fatal(err, left(r))
	}
}

func TestDeleteToldTheFileStaysWhenItCannotBeReadOrChanges(t *testing.T) {
	for name, c := range map[string]struct {
		hook func(*rig) func(op, p string) error
		want error // nil: any error but ErrFileGone
	}{
		"unreadable": {hook: func(*rig) func(string, string) error {
			return func(op, p string) error {
				if op == "read" && p == photoPath {
					return errors.New("offline")
				}
				return nil
			}
		}},
		"changed while read": {want: archive.ErrFileGone, hook: func(r *rig) func(string, string) error {
			stats := 0
			return func(op, p string) error {
				if op == "stat" && p == photoPath {
					if stats++; stats == 2 {
						r.src.SetModTime(photoPath, time.Unix(1, 0))
					}
				}
				return nil
			}
		}},
	} {
		r, rec := restored(t)
		before := left(r)
		r.src.Before = c.hook(r)
		err := r.a.Delete(ctx, rec.ID, archive.DeleteInput{KeepsFile: true})
		r.src.Before = nil
		if err == nil || (c.want != nil) != errors.Is(err, archive.ErrFileGone) || !slices.Equal(before, left(r)) {
			t.Errorf("%s: %v %v", name, err, left(r))
		}
	}
}

func TestDeleteReportsTheCheck(t *testing.T) {
	r, rec := restored(t)
	var stages []archive.Stage
	var total int64
	err := r.a.Delete(ctx, rec.ID, archive.DeleteInput{KeepsFile: true, Progress: func(s archive.Stage, _, n int64) {
		stages, total = append(stages, s), n
	}})
	if err != nil || !slices.Equal(stages, []archive.Stage{archive.Verifying}) || total != rec.Size {
		t.Fatal(err, stages, total)
	}
}

// Two restores that could aim at one name: the second steps around the first.
func TestRestoreStepsAroundAPathInUse(t *testing.T) {
	r, first := archived(t)
	r.src.Put(beside, pngBytes(40, 40))
	second, err := r.a.Archive(ctx, beside, archive.ArchiveInput{})
	if err != nil {
		t.Fatal(err)
	}
	r.src.Put(photoPath, []byte("occupied"))
	started, gate := make(chan struct{}), make(chan struct{})
	blocked := false
	r.src.Before = func(op, p string) error {
		if op == "write" && p == beside && !blocked {
			blocked = true
			close(started)
			<-gate
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { _, err := r.a.Restore(ctx, second.ID, archive.RestoreInput{}); done <- err }()
	<-started
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	got, err := r.a.Restore(c, first.ID, archive.RestoreInput{})
	close(gate)
	if other := <-done; other != nil {
		t.Fatal("the restore that had the name:", other)
	}
	if err != nil || got.Path != "/Fotos/Köln/IMG 1 (restored 2).png" {
		t.Fatal(got, err)
	}
}

func TestArchiveAgainStoresAMissingThumbnail(t *testing.T) {
	r, rec := restored(t)
	p := archive.BucketThumbPath(dk, rec.ID)
	if err := r.dst.Delete(ctx, p, false); err != nil { // archived before thumbnails were stored
		t.Fatal(err)
	}
	if _, err := r.a.Archive(ctx, photoPath, archive.ArchiveInput{}); err != nil {
		t.Fatal(err)
	}
	if got := r.dst.Data(p); len(got) == 0 || !bytes.Equal(got, r.src.Data(archive.ThumbPath(rec.ID))) {
		t.Fatalf("%d bytes", len(got))
	}
}

func TestArchiveAgainKeepsAStoredThumbnail(t *testing.T) {
	r, rec := restored(t)
	p := archive.BucketThumbPath(dk, rec.ID)
	want := r.dst.Data(p)
	r.src.Put(archive.ThumbPath(rec.ID), pngBytes(10, 10))
	if _, err := r.a.Archive(ctx, photoPath, archive.ArchiveInput{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(r.dst.Data(p), want) {
		t.Fatal("replaced")
	}
}

// coarse is a drive without ETags whose times never change.
type coarse struct{ files.FS }

func plainEntry(e files.Entry) files.Entry {
	e.ETag, e.ModTime = "", time.Unix(1_700_000_000, 0)
	return e
}

func (c coarse) Stat(ctx context.Context, p string) (files.Entry, error) {
	e, err := c.FS.Stat(ctx, p)
	return plainEntry(e), err
}

func (c coarse) List(ctx context.Context, p string) ([]files.Entry, error) {
	list, err := c.FS.List(ctx, p)
	for i := range list {
		list[i] = plainEntry(list[i])
	}
	return list, err
}

func TestRecordsAreReadAgainWithoutETags(t *testing.T) {
	r, rec := archived(t)
	b, err := archive.NewBrowser(archive.Source{FS: coarse{r.src}, DriveKey: dk})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.List(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil {
		t.Fatal(err)
	}
	got, _, err := b.List(ctx)
	if err != nil || len(got) != 1 || got[0].Restored == nil {
		t.Fatal(got, err)
	}
}

// touch changes the file's version, not its content, at the given looks at it.
func touch(r *rig, at func(stat int) bool) {
	stats := 0
	r.src.Before = func(op, p string) error {
		if op == "stat" && p == photoPath {
			if stats++; at(stats) {
				r.src.SetModTime(photoPath, time.Unix(int64(stats), 0))
			}
		}
		return nil
	}
}

// The stats of a restored file: is the name free, the entry before the read-back,
// and the looks after it.
func TestRestoreChecksAgainWhenOnlyTheVersionChanges(t *testing.T) {
	r, rec := archived(t)
	touch(r, func(n int) bool { return n == 3 })
	got, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{})
	r.src.Before = nil
	if err != nil || got.Path != photoPath || onDrive(t, r)[rec.ID] != photoPath {
		t.Fatal(got, err)
	}
}

func TestRestoreGivesUpOnAFileThatKeepsChanging(t *testing.T) {
	r, rec := archived(t)
	touch(r, func(n int) bool { return n >= 3 })
	_, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{})
	r.src.Before = nil
	if !errors.Is(err, archive.ErrSourceChanged) || only(t, r).Restored != nil || r.dst.Data(rec.Target.Key) == nil {
		t.Fatal(err)
	}
}
