// Command packassets compresses the same source assets as the development
// installer. The production binary embeds only the resulting ZIP.
package main

import (
	"archive/zip"
	"io"
	"io/fs"
	"log"
	"os"

	bundle "gorgeous-installer"
)

func pack(out io.Writer, assets fs.FS) error {
	w := zip.NewWriter(out)
	if err := w.AddFS(assets); err != nil {
		return err
	}
	return w.Close()
}

func main() {
	f, err := os.Create("build/installer-assets.zip")
	if err != nil {
		log.Fatal(err)
	}
	err = pack(f, bundle.Files)
	closeErr := f.Close()
	if err != nil {
		log.Fatal(err)
	}
	if closeErr != nil {
		log.Fatal(closeErr)
	}
}
