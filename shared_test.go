package archive_test

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"

	odraz "github.com/odrazdotxyz/odraz-go-sdk"
	"github.com/odrazdotxyz/odraz-go-sdk/files"

	archive "github.com/odrazdotxyz/archive-companion"
	"github.com/odrazdotxyz/archive-companion/fakefs"
)

func TestDescriptorSpelling(t *testing.T) {
	want := archive.TargetDescriptor{Endpoint: "https://s3.example.org", Bucket: "b", Prefix: "a/b"}
	for _, endpoint := range []string{"HTTPS://S3.Example.org:443/", "s3.example.org", "https://s3.example.org", " s3.example.org:443 "} {
		got, err := archive.NewTargetDescriptor(endpoint, " b ", "/a/b/")
		if err != nil || got != want {
			t.Errorf("%q: %+v %v", endpoint, got, err)
		}
	}
	for endpoint, spelled := range map[string]string{
		"":                       "", // AWS
		"http://H:9000":          "http://h:9000",
		"http://h:80":            "http://h",
		"http://h:443":           "http://h:443",
		"https://[2001:DB8::1]/": "https://[2001:db8::1]",
	} {
		if got, err := archive.NewTargetDescriptor(endpoint, "b", ""); err != nil || got.Endpoint != spelled || got.Check() != nil {
			t.Errorf("%q: %+v %v", endpoint, got, err)
		}
	}
	for _, endpoint := range []string{
		"https://key:secret@s3.example.org", "https://s3.example.org/secret", "s3.example.org?x=secret",
		"https://s3.example.org#secret", "https://s3.example.org?", "ftp://secret.example.org", "https://", "https://secret host",
		"secret@s3.example.org",
	} {
		_, err := archive.NewTargetDescriptor(endpoint, "b", "")
		if !errors.Is(err, odraz.ErrInvalidPath) || strings.Contains(err.Error(), "secret") {
			t.Errorf("%q: %v", endpoint, err)
		}
	}
	if _, err := archive.NewTargetDescriptor("s3.example.org", "  ", ""); !errors.Is(err, odraz.ErrInvalidPath) {
		t.Errorf("no bucket: %v", err)
	}
}

func TestCheckTargetLeavesNothing(t *testing.T) {
	for name, set := range map[string]func(*fakefs.FS){
		"checksum":    func(*fakefs.FS) {},
		"no checksum": func(f *fakefs.FS) { f.NoChecksum = true },
	} {
		target := fakefs.New()
		set(target)
		if err := archive.CheckTarget(ctx, target); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got := target.Files(); len(got) != 0 {
			t.Errorf("%s: left %v", name, got)
		}
		if !slices.ContainsFunc(target.Log(), func(s string) bool { return strings.HasPrefix(s, "purge /odraz/.check-") }) {
			t.Errorf("%s: nothing was tried: %v", name, target.Log())
		}
	}
}

func TestCheckTargetNeedsDelete(t *testing.T) {
	target := fakefs.New()
	target.Before = func(op, _ string) error {
		if op == "purge" {
			return odraz.ErrPermission
		}
		return nil
	}
	if err := archive.CheckTarget(ctx, target); !errors.Is(err, odraz.ErrPermission) {
		t.Errorf("a key that cannot delete: %v", err)
	}
}

func TestCheckTargetReportsFailures(t *testing.T) {
	damaged := fakefs.New()
	damaged.DamageWrites = ".check-"
	if err := archive.CheckTarget(ctx, damaged); !errors.Is(err, archive.ErrNotVerified) || len(damaged.Files()) != 0 {
		t.Errorf("damaged: %v %v", err, damaged.Files())
	}
	readOnly := fakefs.New()
	readOnly.ReadOnly = true
	if err := archive.CheckTarget(ctx, readOnly); !errors.Is(err, odraz.ErrPermission) {
		t.Errorf("read-only: %v", err)
	}
	if err := archive.CheckTarget(ctx, struct{ files.FS }{fakefs.New()}); !errors.Is(err, odraz.ErrUnsupported) {
		t.Errorf("not an object store: %v", err)
	}
}

func TestBrowserListsWithoutTarget(t *testing.T) {
	r, rec := archived(t)
	b, err := archive.NewBrowser(archive.Source{FS: r.src, DriveKey: dk})
	if err != nil {
		t.Fatal(err)
	}
	path := archive.RecordPath(rec.ID)
	before := r.src.Reads(path)
	for range 2 {
		got, problems, err := b.List(ctx)
		if err != nil || len(problems) != 0 || len(got) != 1 || got[0].ID != rec.ID {
			t.Fatalf("%+v %v %v", got, problems, err)
		}
	}
	if n := r.src.Reads(path) - before; n != 1 {
		t.Errorf("the record was read %d times for two listings", n)
	}
	rc, err := b.Thumbnail(ctx, rec.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if data, _ := io.ReadAll(rc); len(data) == 0 {
		t.Error("empty thumbnail")
	}
	if _, err := b.Thumbnail(ctx, "../x"); !errors.Is(err, archive.ErrBadRecord) {
		t.Errorf("bad id: %v", err)
	}
	if _, err := archive.NewBrowser(archive.Source{FS: r.src, DriveKey: "No Key"}); !errors.Is(err, archive.ErrBadRecord) {
		t.Errorf("bad drive key: %v", err)
	}
}
