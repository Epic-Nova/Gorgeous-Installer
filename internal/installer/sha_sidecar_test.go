package installer

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"gorgeous-installer/internal/config"
)

func TestSelectedDownloadSHA(t *testing.T) {
	dir := t.TempDir()
	pack := &config.PackVersion{Version: "Universal", Path: filepath.Join(dir, "pack")}
	for _, name := range []string{"Gorgeous-Installer-LoadingScreensLab.exe", "Gorgeous-Installer-Lab-linux-amd64", "Lab-linux-amd64.tar.gz", "Manual  Pack.zip"} {
		t.Run(name, func(t *testing.T) {
			target := filepath.Join(dir, name)
			sidecar := target + ".sha256"
			body := []byte("installer or archive bytes")
			hash := fmt.Sprintf("%x", sha256.Sum256(body))
			write := func(file, data string) {
				t.Helper()
				if err := os.WriteFile(file, []byte(data), 0600); err != nil {
					t.Fatal(err)
				}
			}
			write(target, string(body))
			for _, line := range []string{hash + " *" + name, hash + "  " + name, hash, "\ufeff" + hash + "\r\n"} {
				write(sidecar, line)
				report, err := ValidateSelectedSHA(pack, sidecar)
				if err != nil || !report.IsValid() || report.Download != name || report.MatchedFiles != 1 {
					t.Errorf("download sidecar %q = %+v, %v", line, report, err)
				}
			}
			for _, line := range []string{hash + " *../" + name, hash + " *sub/../" + name, hash + " *C:\\path\\" + name, hash + " *another.exe", hash + " *" + name + "\n" + hash + " *other", "broken"} {
				write(sidecar, line)
				if _, err := ValidateSelectedSHA(pack, sidecar); err == nil {
					t.Errorf("accepted wrong sidecar entry %q", line)
				}
			}
			write(sidecar, hash+" *"+name)
			write(target, "modified")
			report, err := ValidateSelectedSHA(nil, sidecar)
			if err != nil || report.IsValid() || len(report.Mismatches) != 1 {
				t.Fatalf("modified file: %+v, %v", report, err)
			}
			if err := os.Rename(target, target+".renamed"); err != nil {
				t.Fatal(err)
			}
			report, err = ValidateSelectedSHA(pack, sidecar)
			if err != nil || report.IsValid() || len(report.MissingFiles) != 1 {
				t.Fatalf("missing file: %+v, %v", report, err)
			}
		})
	}
}

func TestPayloadSHAStaysInPack(t *testing.T) {
	dir := t.TempDir()
	pack := &config.PackVersion{Version: "Universal", Path: filepath.Join(dir, "payload"), SHAFile: filepath.Join(dir, "manifest.sha256")}
	if err := os.Mkdir(pack.Path, 0755); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		filepath.Join(pack.Path, "part.exe"): "packed",
		filepath.Join(dir, "part.exe"):       "elsewhere",
		pack.SHAFile:                         fmt.Sprintf("%x *part.exe\n", sha256.Sum256([]byte("packed"))),
	} {
		if err := os.WriteFile(name, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, selected := range []string{"", pack.SHAFile} {
		report, err := ValidateSelectedSHA(pack, selected)
		if err != nil || !report.IsValid() || report.Download != "" || report.MatchedFiles != 1 {
			t.Fatalf("payload: %+v, %v", report, err)
		}
	}
}
