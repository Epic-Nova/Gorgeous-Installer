//go:build packedassets

package bundle

import (
	"archive/zip"
	_ "embed"
	"strings"
)

//go:embed build/installer-assets.zip
var archive string

// Files serves the same fs.FS interface as the development build. Files are
// decompressed individually on demand, without extracting the archive to disk.
var Files = openArchive()

func openArchive() *zip.Reader {
	reader, err := zip.NewReader(strings.NewReader(archive), int64(len(archive)))
	if err != nil {
		panic("invalid embedded installer archive: " + err.Error())
	}
	return reader
}
