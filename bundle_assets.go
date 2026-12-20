package bundle

import (
	"io/fs"
)

func ReadFile(name string) ([]byte, error) {
	return fs.ReadFile(Files, name)
}

func ReadDir(name string) ([]fs.DirEntry, error) {
	return fs.ReadDir(Files, name)
}

func Stat(name string) (fs.FileInfo, error) {
	return fs.Stat(Files, name)
}
