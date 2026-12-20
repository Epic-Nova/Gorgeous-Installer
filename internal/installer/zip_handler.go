package installer

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorgeous-installer/internal/safepath"
	"gorgeous-installer/internal/unreal"
)

type UpdateInstruction struct {
	Action string `json:"Action"` // Repair, Delete, Update, Install
	Target string `json:"Target"` // Relative path
	Source string `json:"Source"` // Relative path in zip
}

type UpdateManifest struct {
	PluginName   string              `json:"PluginName"`
	Version      string              `json:"Version"`
	Instructions []UpdateInstruction `json:"Instructions"`
}

// ProcessZipUpdate keeps the offline UpdateInstructions.json workflow.
func ProcessZipUpdate(zipPath, projectPath string, pidToWait int) error {
	return ProcessZipUpdateWithChecksum(zipPath, projectPath, pidToWait, "")
}

// ProcessZipUpdateWithChecksum verifies the exact archive after Unreal exits.
// An empty expected digest is reserved for explicit offline instruction ZIPs.
func ProcessZipUpdateWithChecksum(zipPath, projectPath string, pidToWait int, expectedSHA string) error {
	if pidToWait > 0 {
		fmt.Printf("Waiting for Unreal Editor (PID: %d) to close gracefully...\n", pidToWait)
		if err := waitForProcessExit(pidToWait); err != nil {
			return err
		}
	}

	tempDir, err := os.MkdirTemp("", "gorgeous-update-*")
	if err != nil {
		return fmt.Errorf("failed to create temp dir: %w", err)
	}
	defer os.RemoveAll(tempDir)

	archive, err := extractUpdateZip(zipPath, tempDir, expectedSHA)
	if err != nil {
		return fmt.Errorf("failed to extract zip: %w", err)
	}

	pluginName := os.Getenv("GORGEOUS_UPDATE_TARGET")
	if !safepath.PluginName(pluginName) {
		return fmt.Errorf("select the target explicitly with --target-plugin")
	}
	version, enginePath, err := unreal.GetEngineVersionFromProject(projectPath)
	if err != nil {
		return fmt.Errorf("failed to locate project/engine: %w", err)
	}
	manifest, err := updateManifest(tempDir, pluginName, version, expectedSHA != "")
	if err != nil {
		return err
	}
	pluginPath, err := unreal.LocatePluginByName(projectPath, enginePath, pluginName)
	if err != nil {
		return fmt.Errorf("failed to locate plugin %s: %w", pluginName, err)
	}
	if err := applyUpdateFiles(tempDir, pluginPath, manifest); err != nil {
		return err
	}

	fmt.Println("Updates applied successfully! Initiating recompilation...")

	clearVerifiedBinaryChecksums(projectPath, pluginName)

	inst := NewInstaller(pluginPath, "", nil, "", projectPath, enginePath)
	inst.RecompileOnly = true
	inst.StatusLogger = func(msg string, args ...any) {
		fmt.Printf("[Compile] "+msg+"\n", args...)
	}
	if err := inst.Install(); err != nil {
		return err
	}
	if expectedSHA != "" {
		cleanupUpdateArchive(projectPath, zipPath, archive)
	}
	return nil
}

func applyUpdateFiles(tempDir, pluginPath string, manifest UpdateManifest) error {
	// Validate the entire transaction before making the first change.
	for _, inst := range manifest.Instructions {
		if _, err := safepath.Inside(pluginPath, inst.Target); err != nil {
			return err
		}
		switch strings.ToUpper(inst.Action) {
		case "DELETE":
		case "UPDATE", "REPAIR", "INSTALL":
			if _, err := safepath.Inside(tempDir, inst.Source); err != nil {
				return err
			}
		default:
			return fmt.Errorf("unknown update action %q", inst.Action)
		}
	}
	fmt.Printf("Applying updates to %s at %s\n", manifest.PluginName, pluginPath)

	for _, inst := range manifest.Instructions {
		targetAbs, err := safepath.Inside(pluginPath, inst.Target)
		if err != nil {
			return err
		}
		var sourceAbs string
		if strings.ToUpper(inst.Action) != "DELETE" {
			sourceAbs, err = safepath.Inside(tempDir, inst.Source)
			if err != nil {
				return err
			}
		}

		switch strings.ToUpper(inst.Action) {
		case "DELETE":
			fmt.Printf("Deleting %s\n", targetAbs)
			if err := os.RemoveAll(targetAbs); err != nil {
				return err
			}
		case "UPDATE", "REPAIR", "INSTALL":
			fmt.Printf("%s %s\n", inst.Action, targetAbs)
			if err := copyFileOrDir(sourceAbs, targetAbs); err != nil {
				return fmt.Errorf("failed to %s %s: %w", inst.Action, inst.Target, err)
			}
		default:
			fmt.Printf("Unknown action: %s\n", inst.Action)
		}
	}

	return nil
}

func clearVerifiedBinaryChecksums(projectPath, pluginName string) {
	if strings.EqualFold(filepath.Ext(projectPath), ".uproject") {
		projectPath = filepath.Dir(projectPath)
	}
	persistentDataPath := filepath.Join(projectPath, "Saved", "GorgeousThings", "GorgeousPersistentData.json")
	data, err := os.ReadFile(persistentDataPath)
	if err != nil {
		return
	}

	var persistentData map[string]interface{}
	if err := json.Unmarshal(data, &persistentData); err != nil {
		return
	}

	verifiedChecksums, ok := persistentData["VerifiedBinaryChecksums"].(map[string]interface{})
	if !ok {
		return
	}

	if pluginName != "" {
		delete(verifiedChecksums, pluginName)
	} else {
		persistentData["VerifiedBinaryChecksums"] = make(map[string]interface{})
	}

	updatedData, err := json.MarshalIndent(persistentData, "", "\t")
	if err != nil {
		return
	}

	os.WriteFile(persistentDataPath, updatedData, 0644)
}

func waitForProcessExit(pid int) error {
	for {
		if !isProcessRunning(pid) {
			return nil
		}
		time.Sleep(1 * time.Second)
	}
}

func extractZip(src, dest string) error {
	_, err := extractUpdateZip(src, dest, "")
	return err
}

func extractUpdateZip(src, dest, expectedSHA string) (os.FileInfo, error) {
	file, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("update must be a regular ZIP file")
	}
	if expectedSHA != "" {
		expected, err := hex.DecodeString(expectedSHA)
		if err != nil || len(expected) != sha256.Size {
			return nil, fmt.Errorf("invalid expected update SHA-256")
		}
		h := sha256.New()
		if _, err := io.CopyN(h, file, info.Size()); err != nil {
			return nil, err
		}
		if !bytes.Equal(h.Sum(nil), expected) {
			return nil, fmt.Errorf("update ZIP SHA-256 mismatch")
		}
	}
	// zip.NewReader reads this same file descriptor via ReadAt. A replacement
	// at the original path during verification cannot change the archive read.
	reader, err := zip.NewReader(file, info.Size())
	if err != nil {
		return nil, err
	}
	if err := extractUpdateEntries(reader, dest); err != nil {
		return nil, err
	}
	if after, err := file.Stat(); err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, fmt.Errorf("update ZIP changed during extraction")
	}
	return info, nil
}

func extractUpdateEntries(r *zip.Reader, dest string) error {
	for _, f := range r.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive symlinks forbidden")
		}
		if _, err := safepath.Inside(dest, f.Name); err != nil {
			return err
		}
	}
	for _, f := range r.File {
		if f.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("archive symlinks forbidden")
		}
		fpath, err := safepath.Inside(dest, f.Name)
		if err != nil {
			return err
		}
		if !strings.HasPrefix(fpath, filepath.Clean(dest)+string(os.PathSeparator)) {
			return fmt.Errorf("illegal file path: %s", fpath)
		}

		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(fpath, os.ModePerm); err != nil {
				return err
			}
			continue
		}

		if err := os.MkdirAll(filepath.Dir(fpath), os.ModePerm); err != nil {
			return err
		}

		outFile, err := os.OpenFile(fpath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil {
			return err
		}

		rc, err := f.Open()
		if err != nil {
			outFile.Close()
			return err
		}

		_, err = io.Copy(outFile, rc)
		if err := errors.Join(err, outFile.Close(), rc.Close()); err != nil {
			return err
		}
	}
	return nil
}

func copyFileOrDir(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return copyDir(src, dst)
	}
	return zipCopyFile(src, dst)
}

func copyDir(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, os.ModePerm)
		}
		return zipCopyFile(path, target)
	})
}

func zipCopyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	os.MkdirAll(filepath.Dir(dst), os.ModePerm)
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	_, err = io.Copy(out, in)
	return err
}
