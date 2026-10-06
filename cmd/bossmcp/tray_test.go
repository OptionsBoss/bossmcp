package main

import "testing"

// The tray icon is decoded at startup from the root module's embedded
// favicon; this pins that the .ico gen-favicon.go writes stays decodable
// here, so a regenerated favicon can't silently break bossmcp's startup.
func TestTrayIconsDecodeEmbeddedFavicon(t *testing.T) {
	icons, err := trayIcons()
	if err != nil {
		t.Fatal(err)
	}
	want := []int{16, 32, 48}
	if len(icons) != len(want) {
		t.Fatalf("got %d icons, want %d", len(icons), len(want))
	}
	for i, img := range icons {
		if b := img.Bounds(); b.Dx() != want[i] || b.Dy() != want[i] {
			t.Fatalf("icon %d is %dx%d, want %dx%d", i, b.Dx(), b.Dy(), want[i], want[i])
		}
	}
}

func TestDecodeICORejectsGarbage(t *testing.T) {
	for _, b := range [][]byte{nil, []byte("not an icon"), {0, 0, 1, 0, 1, 0}} {
		if _, err := decodeICO(b); err == nil {
			t.Fatalf("decodeICO(%q) succeeded", b)
		}
	}
}
