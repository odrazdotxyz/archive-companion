package archive_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image/jpeg"
	"strings"
	"testing"

	archive "github.com/odrazdotxyz/archive-companion"
)

// declaredHuge is a PNG header that claims 100000 x 100000 pixels.
func declaredHuge() []byte {
	ihdr := []byte("IHDR")
	ihdr = binary.BigEndian.AppendUint32(ihdr, 100000)
	ihdr = binary.BigEndian.AppendUint32(ihdr, 100000)
	ihdr = append(ihdr, 8, 2, 0, 0, 0)
	out := binary.BigEndian.AppendUint32([]byte("\x89PNG\r\n\x1a\n"), 13)
	out = append(out, ihdr...)
	return binary.BigEndian.AppendUint32(out, crc32.ChecksumIEEE(ihdr))
}

func TestArchiveStoresTheThumbnailInTheTarget(t *testing.T) {
	r, rec := archived(t)
	check := func(id string) {
		t.Helper()
		got, want := r.dst.Data(archive.BucketThumbPath(dk, id)), r.src.Data(archive.ThumbPath(id))
		if len(want) == 0 || !bytes.Equal(got, want) {
			t.Fatalf("stored %d bytes, drive %d", len(got), len(want))
		}
	}
	check(rec.ID)
	r.src.Put("/clip.mp4", []byte("not really a video"))
	video, err := r.a.Archive(ctx, "/clip.mp4", archive.ArchiveInput{Thumbnail: pngBytes(20, 10)})
	if err != nil || video.Thumb.Placeholder {
		t.Fatal(video.Thumb, err)
	}
	check(video.ID)
}

func TestThumbnailStoreFailureKeepsTheArchive(t *testing.T) {
	r := newRig(t, archive.VerifyChecksum)
	r.dst.Before = func(op, p string) error {
		if op == "write" && strings.HasSuffix(p, ".jpg") && strings.Contains(p, "/records/") {
			return errors.New("refused")
		}
		return nil
	}
	rec, err := r.a.Archive(ctx, photoPath, archive.ArchiveInput{})
	if err != nil || r.src.Has(photoPath) || r.dst.Has(archive.BucketThumbPath(dk, rec.ID)) {
		t.Fatalf("%v %v", err, r.dst.Files())
	}
}

func TestRescanBringsTheThumbnailBack(t *testing.T) {
	r, rec := archived(t)
	lost(t, r, rec.ID)
	reads := r.dst.Reads(rec.Target.Key)
	got, err := r.a.Rescan(ctx)
	if err != nil || len(got.Rebuilt) != 1 || len(got.Problems) != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	th := got.Rebuilt[0].Thumb
	if th.Placeholder || th.W != rec.Thumb.W || th.H != rec.Thumb.H {
		t.Fatalf("thumb %+v, was %+v", th, rec.Thumb)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(r.src.Data(archive.ThumbPath(rec.ID))))
	if err != nil || cfg.Width != th.W || cfg.Height != th.H {
		t.Fatal(cfg, err)
	}
	if r.dst.Reads(rec.Target.Key) != reads {
		t.Fatal("the original was downloaded")
	}
}

func TestRescanUsesThePlaceholderWithoutAUsableThumbnail(t *testing.T) {
	for name, stored := range map[string][]byte{
		"absent":    nil,
		"garbage":   []byte("not a picture"),
		"too large": append(pngBytes(20, 10), make([]byte, 2<<20)...),
		"huge":      declaredHuge(),
	} {
		r, rec := archived(t)
		p := archive.BucketThumbPath(dk, rec.ID)
		if stored == nil {
			if err := r.dst.Delete(ctx, p, false); err != nil {
				t.Fatal(err)
			}
		} else {
			r.dst.Put(p, stored)
		}
		lost(t, r, rec.ID)
		got, err := r.a.Rescan(ctx)
		if err != nil || len(got.Rebuilt) != 1 || len(got.Problems) != 0 || !got.Rebuilt[0].Thumb.Placeholder {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}

func TestDeletePurgesTheStoredThumbnail(t *testing.T) {
	r, rec := archived(t)
	if err := r.a.Delete(ctx, rec.ID, archive.DeleteInput{}); err != nil || r.dst.Has(archive.BucketThumbPath(dk, rec.ID)) {
		t.Fatal(err, r.dst.Files())
	}
	r = newRig(t, archive.VerifyChecksum)
	r.src.Before = func(op, p string) error {
		if op == "write" && strings.HasPrefix(p, archive.Dir) && strings.HasSuffix(p, ".json") {
			return errors.New("full")
		}
		return nil
	}
	if _, err := r.a.Archive(ctx, photoPath, archive.ArchiveInput{}); err == nil {
		t.Fatal("success")
	}
	for _, p := range r.dst.Files() {
		if strings.HasSuffix(p, ".jpg") {
			t.Errorf("left %s", p)
		}
	}
}
