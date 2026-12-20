package main

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestCompressedAssets(t *testing.T) {
	assets := fstest.MapFS{
		"config.json":               {Data: []byte("{}")},
		"icon.png":                  {Data: []byte("icon")},
		"packs/5.4/manifest.sha256": {Data: []byte("manifest")},
		"packs/5.4/example/Content/Ünicode task.uasset": {Data: bytes.Repeat([]byte("asset"), 8192)},
	}
	var b bytes.Buffer
	if err := pack(&b, assets); err != nil {
		t.Fatal(err)
	}
	if b.Len() >= 8192 {
		t.Fatalf("uncompressed payload, %d bytes", b.Len())
	}
	r, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for name, input := range assets {
		data, err := fs.ReadFile(r, name)
		if err != nil || !bytes.Equal(data, input.Data) {
			t.Fatalf("changed %q: %v", name, err)
		}
	}
	if err := fstest.TestFS(r, "packs/5.4/example/Content", "config.json", "icon.png"); err != nil {
		t.Fatal(err)
	}
}
