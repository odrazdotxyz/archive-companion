package archive_test

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"

	archive "github.com/odrazdotxyz/archive-companion"
)

const beside = "/Fotos/Köln/IMG 1 (restored).png"

// restored returns a rig whose photo has been archived and restored, and the
// record as it is then.
func restored(t *testing.T) (*rig, archive.Record) {
	t.Helper()
	r, rec := archived(t)
	if _, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil {
		t.Fatal(err)
	}
	return r, only(t, r)
}

func only(t *testing.T, r *rig) archive.Record {
	t.Helper()
	recs := r.records()
	if len(recs) != 1 {
		t.Fatalf("%d records", len(recs))
	}
	return recs[0]
}

func onDrive(t *testing.T, r *rig) map[string]string {
	t.Helper()
	recs, _, err := r.a.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got, problems := r.a.OnDrive(ctx, recs)
	if len(problems) != 0 {
		t.Fatal(problems)
	}
	return got
}

// kept fails unless everything of the item is still there.
func kept(t *testing.T, r *rig, rec archive.Record) {
	t.Helper()
	if !bytes.Equal(r.dst.Data(rec.Target.Key), r.photo) || !r.dst.Has(archive.BucketRecordPath(dk, rec.ID)) ||
		!r.dst.Has(archive.BucketThumbPath(dk, rec.ID)) || !r.src.Has(archive.RecordPath(rec.ID)) || !r.src.Has(archive.ThumbPath(rec.ID)) {
		t.Fatalf("not kept: %v", left(r))
	}
}

func TestRestoreKeepsTheCopyAndTheRecord(t *testing.T) {
	r, rec := restored(t)
	kept(t, r, rec)
	if !bytes.Equal(r.src.Data(photoPath), r.photo) {
		t.Fatal("content differs")
	}
	st, err := r.src.Stat(ctx, photoPath)
	if err != nil || rec.Restored == nil || rec.Restored.Path != photoPath || !rec.RestoredAs(st) {
		t.Fatalf("%+v %v", rec.Restored, err)
	}
	if got := onDrive(t, r); !maps.Equal(got, map[string]string{rec.ID: photoPath}) {
		t.Fatal(got)
	}
	if slices.ContainsFunc(r.dst.Log(), func(s string) bool { return strings.HasPrefix(s, "purge ") }) {
		t.Fatal("something was purged")
	}
	if b := r.dst.Data(archive.BucketRecordPath(dk, rec.ID)); bytes.Contains(b, []byte(`"restored"`)) {
		t.Fatalf("the target's record has the note: %s", b)
	}
}

func TestRestoredNoteEndsWithTheVersion(t *testing.T) {
	for name, change := range map[string]func(*rig){
		"edited":  func(r *rig) { r.src.Put(photoPath, r.photo) }, // the same bytes, another version
		"deleted": func(r *rig) { _ = r.src.Delete(ctx, photoPath, false) },
		"moved": func(r *rig) {
			_ = r.src.Delete(ctx, photoPath, false)
			r.src.Put("/elsewhere.png", r.photo)
		},
	} {
		r, _ := restored(t)
		change(r)
		if got := onDrive(t, r); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestRestoredAs(t *testing.T) {
	at := time.Date(2026, 1, 2, 3, 4, 5, 6, time.UTC)
	note := func(etag string, mod time.Time) archive.Record {
		return archive.Record{Restored: &archive.Restored{Path: "/a.png", Size: 3, ETag: etag, ModTime: mod}}
	}
	file := func(etag string, mod time.Time) files.Entry { return files.Entry{Size: 3, ETag: etag, ModTime: mod} }
	other := file("e", at)
	other.Size = 4
	dir := file("e", at)
	dir.IsDir = true
	for name, c := range map[string]struct {
		r    archive.Record
		e    files.Entry
		want bool
	}{
		"same ETag":           {note("e", at), file("e", at.Add(time.Hour)), true},
		"other ETag":          {note("e", at), file("f", at), false},
		"ETag gone":           {note("e", at), file("", at), false},
		"ETag appeared":       {note("", at), file("e", at), false},
		"same time":           {note("", at), file("", at), true},
		"other time":          {note("", at), file("", at.Add(time.Second)), false},
		"nothing to go by":    {note("", time.Time{}), file("", time.Time{}), false},
		"other size":          {note("e", at), other, false},
		"directory":           {note("e", at), dir, false},
		"never been restored": {archive.Record{}, file("e", at), false},
	} {
		if got := c.r.RestoredAs(c.e); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

func TestRestoreAgainDoesNothingWhileTheFileIsThere(t *testing.T) {
	r, rec := archived(t)
	r.src.Put(photoPath, []byte("occupied"))
	if got, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil || got.Path != beside {
		t.Fatal(got, err)
	}
	if err := r.src.Delete(ctx, photoPath, false); err != nil {
		t.Fatal(err)
	}
	got, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{})
	if err != nil || got.Path != beside || r.src.Has(photoPath) {
		t.Fatal(got, err, r.src.Files())
	}
}

func TestRestoreAfterAnEditGoesBeside(t *testing.T) {
	r, rec := restored(t)
	r.src.Put(photoPath, []byte("edited"))
	got, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{})
	if err != nil || got.Path != beside || string(r.src.Data(photoPath)) != "edited" {
		t.Fatal(got, err)
	}
	if m := onDrive(t, r); m[rec.ID] != beside {
		t.Fatal(m)
	}
}

func TestRestoreIdenticalFileIsNoted(t *testing.T) {
	r, rec := archived(t)
	r.src.Put(photoPath, r.photo)
	r.src.Before = func(op, p string) error {
		if op == "write" && p == photoPath {
			t.Error("written again")
		}
		return nil
	}
	got, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{})
	if err != nil || got.Path != photoPath || onDrive(t, r)[rec.ID] != photoPath {
		t.Fatal(got, err)
	}
}

func TestRestoreDoesNotNoteAFileChangedWhileChecking(t *testing.T) {
	r, rec := archived(t)
	stats := 0
	r.src.Before = func(op, p string) error {
		// The stats of the destination: is it free, the entry before the
		// read-back, and the look after it.
		if op == "stat" && p == photoPath {
			if stats++; stats == 3 {
				r.src.Put(photoPath, []byte("changed meanwhile"))
			}
		}
		return nil
	}
	_, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{})
	r.src.Before = nil
	if !errors.Is(err, archive.ErrSourceChanged) || only(t, r).Restored != nil {
		t.Fatal(err, only(t, r).Restored)
	}
	if string(r.src.Data(photoPath)) != "changed meanwhile" || r.dst.Data(rec.Target.Key) == nil {
		t.Fatal(left(r))
	}
}

func TestRestoreNoteWriteFailureIsRetryable(t *testing.T) {
	r, rec := archived(t)
	r.src.Before = func(op, p string) error {
		if op == "write" && p == archive.RecordPath(rec.ID) {
			return errors.New("full")
		}
		return nil
	}
	if _, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err == nil {
		t.Fatal("success")
	}
	r.src.Before = nil
	got, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{})
	if err != nil || got.Path != photoPath || r.src.Has(beside) || onDrive(t, r)[rec.ID] != photoPath {
		t.Fatal(got, err, r.src.Files())
	}
}

type readOnly struct{ archivedTarget }

type archivedTarget interface {
	files.FS
	files.ObjectStore
}

func (r readOnly) Capabilities() files.Capabilities { return files.Capabilities{ReadOnly: true} }

func TestRestoreFromAReadOnlyTarget(t *testing.T) {
	r, rec := archived(t)
	a, err := archive.New(archive.Source{FS: r.src, DriveKey: dk}, archive.Target{FS: readOnly{r.dst}, Descriptor: desc}, archive.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil || !r.src.Has(photoPath) {
		t.Fatal(err)
	}
}

// restoredIn archives and restores a photo at each path.
func restoredIn(t *testing.T, paths ...string) *rig {
	t.Helper()
	r := newRig(t, archive.VerifyChecksum)
	for _, p := range paths {
		r.src.Put(p, r.photo)
		rec, err := r.a.Archive(context.Background(), p, archive.ArchiveInput{})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestOnDriveListsEachFolderOnce(t *testing.T) {
	r := restoredIn(t, "/a/1.png", "/a/2.png", "/b/3.png")
	recs, _, err := r.a.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var calls []string
	r.src.Before = func(op, p string) error { calls = append(calls, op+" "+p); return nil }
	got, problems := r.a.OnDrive(ctx, recs)
	if len(got) != 3 || len(problems) != 0 || !slices.Equal(calls, []string{"list /a", "list /b"}) {
		t.Fatal(got, problems, calls)
	}
}

func TestOnDriveReportsAnUnreadableFolder(t *testing.T) {
	r := restoredIn(t, "/a/1.png", "/b/2.png", "/c/3.png")
	recs, _, err := r.a.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	r.src.Before = func(op, p string) error {
		switch {
		case op == "list" && p == "/a":
			return errors.New("offline")
		case op == "list" && p == "/b":
			return odraz.ErrNotFound
		}
		return nil
	}
	got, problems := r.a.OnDrive(ctx, recs)
	if len(got) != 1 || len(problems) != 1 || problems[0].Path != "/a" {
		t.Fatal(got, problems)
	}
}

// writes counts the uploads of the original to the target.
func writes(r *rig, key string) (n int) {
	for _, s := range r.dst.Log() {
		if s == "write "+key {
			n++
		}
	}
	return n
}

func TestArchiveAgainUploadsNothing(t *testing.T) {
	for _, at := range []string{photoPath, beside} {
		r, rec := archived(t)
		if at == beside {
			r.src.Put(photoPath, []byte("occupied"))
		}
		if got, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil || got.Path != at {
			t.Fatal(got, err)
		}
		again, err := r.a.Archive(ctx, at, archive.ArchiveInput{})
		if err != nil || again.ID != rec.ID || again.Restored != nil || again.OriginalPath != photoPath {
			t.Fatalf("%s: %+v %v", at, again, err)
		}
		if r.src.Has(at) || writes(r, rec.Target.Key) != 1 {
			t.Fatal(at, r.src.Files(), r.dst.Log())
		}
		if got := only(t, r); got.Restored != nil {
			t.Fatalf("%s: the note stays: %+v", at, got.Restored)
		}
		kept(t, r, rec)
	}
}

// A file identical to the original, back at the original path while the restored
// one is beside it: archiving it leaves the note about the other file.
func TestArchiveAtTheOriginalPathKeepsTheNoteOfAnotherFile(t *testing.T) {
	r, rec := archived(t)
	r.src.Put(photoPath, []byte("occupied"))
	if _, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil {
		t.Fatal(err)
	}
	r.src.Put(photoPath, r.photo)
	if _, err := r.a.Archive(ctx, photoPath, archive.ArchiveInput{}); err != nil {
		t.Fatal(err)
	}
	if got := onDrive(t, r); got[rec.ID] != beside {
		t.Fatal(got)
	}
}

func TestArchiveOfAnEditedRestoredFileIsANewItem(t *testing.T) {
	r, rec := restored(t)
	r.src.Put(photoPath, pngBytes(30, 30))
	again, err := r.a.Archive(ctx, photoPath, archive.ArchiveInput{})
	if err != nil || again.ID == rec.ID {
		t.Fatal(again.ID, err)
	}
	if len(r.records()) != 2 || !bytes.Equal(r.dst.Data(rec.Target.Key), r.photo) {
		t.Fatal(left(r))
	}
}

func TestArchiveAgainWithADamagedCopyUploadsAgain(t *testing.T) {
	r, rec := archived(t)
	r.src.Put(photoPath, []byte("occupied"))
	if _, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil {
		t.Fatal(err)
	}
	r.dst.Corrupt(rec.Target.Key)
	again, err := r.a.Archive(ctx, beside, archive.ArchiveInput{})
	if err != nil || again.ID == rec.ID || !bytes.Equal(r.dst.Data(again.Target.Key), r.photo) {
		t.Fatal(again.ID, err)
	}
}

func TestDeleteLeavesTheRestoredFile(t *testing.T) {
	r, rec := restored(t)
	if err := r.a.Delete(ctx, rec.ID, archive.DeleteInput{KeepsFile: true}); err != nil {
		t.Fatal(err)
	}
	if l := left(r); len(l) != 0 || !bytes.Equal(r.src.Data(photoPath), r.photo) {
		t.Fatal(l, r.src.Files())
	}
}

func TestDeleteToldTheFileStaysRefusesWhenItDoesNot(t *testing.T) {
	for name, prepare := range map[string]func(t *testing.T) (*rig, archive.Record){
		"never restored": archived,
		"file deleted": func(t *testing.T) (*rig, archive.Record) {
			r, rec := restored(t)
			_ = r.src.Delete(ctx, photoPath, false)
			return r, rec
		},
		"file edited": func(t *testing.T) (*rig, archive.Record) {
			r, rec := restored(t)
			r.src.Put(photoPath, []byte("edited"))
			return r, rec
		},
	} {
		r, rec := prepare(t)
		before := left(r)
		err := r.a.Delete(ctx, rec.ID, archive.DeleteInput{KeepsFile: true})
		if !errors.Is(err, archive.ErrFileGone) || !slices.Equal(before, left(r)) {
			t.Errorf("%s: %v, %v", name, err, left(r))
		}
		if err := r.a.Delete(ctx, rec.ID, archive.DeleteInput{}); err != nil || r.dst.Data(rec.Target.Key) != nil {
			t.Errorf("%s: plain delete: %v", name, err)
		}
	}
	r, rec := restored(t)
	before := left(r)
	r.src.Before = func(op, p string) error {
		if op == "stat" && p == photoPath {
			return errors.New("offline")
		}
		return nil
	}
	err := r.a.Delete(ctx, rec.ID, archive.DeleteInput{KeepsFile: true})
	r.src.Before = nil
	if err == nil || errors.Is(err, archive.ErrFileGone) || !slices.Equal(before, left(r)) {
		t.Fatal(err, left(r))
	}
}

// Deleting a backup while the restored file, under another name, is archived
// again: the content must survive either way.
func TestDeleteWaitsForAnArchiveOfTheRestoredFile(t *testing.T) {
	r, rec := archived(t)
	r.src.Put(photoPath, []byte("occupied"))
	if _, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	r.src.Before = func(op, p string) error {
		if op == "deletematch" && p == beside {
			r.src.Before = nil
			go func() { done <- r.a.Delete(ctx, rec.ID, archive.DeleteInput{KeepsFile: true}) }()
			select {
			case err := <-done:
				done <- err
			case <-time.After(300 * time.Millisecond):
			}
		}
		return nil
	}
	if _, err := r.a.Archive(ctx, beside, archive.ArchiveInput{}); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, archive.ErrFileGone) {
		t.Fatalf("delete: %v", err)
	}
	if !somewhere(r) {
		t.Fatal("the photo is nowhere", r.src.Files(), r.dst.Files())
	}
}

func TestDeleteAndArchiveOfARestoredCopyCannotLoseIt(t *testing.T) {
	for i := range 200 {
		r := newRig(t, archive.VerifyChecksum)
		r.photo = pngBytes(8, 4)
		r.src.Put(photoPath, r.photo)
		rec, err := r.a.Archive(ctx, photoPath, archive.ArchiveInput{})
		if err != nil {
			t.Fatal(err)
		}
		r.src.Put(photoPath, []byte("occupied"))
		if _, err := r.a.Restore(ctx, rec.ID, archive.RestoreInput{}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Add(2)
		go func() { defer wg.Done(); _ = r.a.Delete(ctx, rec.ID, archive.DeleteInput{KeepsFile: true}) }()
		go func() { defer wg.Done(); _, _ = r.a.Archive(ctx, beside, archive.ArchiveInput{}) }()
		wg.Wait()
		if !somewhere(r) {
			t.Fatalf("round %d: the photo is nowhere: %v %v", i, r.src.Files(), r.dst.Files())
		}
	}
}
