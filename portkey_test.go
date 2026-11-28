package archive_test

import (
	"testing"

	archive "github.com/odrazdotxyz/archive-companion"
)

// A default port says nothing: with and without it is the same server, so the same drive.
func TestDriveKeyIgnoresTheDefaultPort(t *testing.T) {
	key := func(server string) string { return archive.DriveKey(server, "u", "d") }
	for with, without := range map[string]string{
		"https://Cloud.Example.org:443":  "https://cloud.example.org",
		"HTTP://cloud.example.org:80/nc": "http://cloud.example.org/nc",
		"https://[2001:db8::1]:443/":     "https://[2001:db8::1]",
		"https://cloud.example.org:":     "https://cloud.example.org",
	} {
		if key(with) != key(without) {
			t.Errorf("%s and %s differ", with, without)
		}
	}
	for _, other := range []string{"https://cloud.example.org:80", "https://cloud.example.org:8443", "http://cloud.example.org:443", "https://cloud.example.org:4430"} {
		scheme := other[:5]
		base := "https://cloud.example.org"
		if scheme == "http:" {
			base = "http://cloud.example.org"
		}
		if key(other) == key(base) {
			t.Errorf("%s lost its port", other)
		}
	}
}

func TestValidID(t *testing.T) {
	if !archive.ValidID("01BX5ZZKBKACTAV9WEVGEMMVRZ") {
		t.Error("a ULID is an id")
	}
	for _, id := range []string{"", "x", "01bx5zzkbkactav9wevgemmvrz", "../01BX5ZZKBKACTAV9WEVGEMMVRZ", "01BX5ZZKBKACTAV9WEVGEMMVRZ.json"} {
		if archive.ValidID(id) {
			t.Errorf("%q is not", id)
		}
	}
}
