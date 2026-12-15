//go:build windows

package settings

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows/registry"
	"gorgeous-installer/internal/selfinstall"
)

const installerProgID = selfinstall.ProjectProgID

// UserChoice is deliberately untouched. Modern Windows users choose their
// effective default through Windows Settings; this updates the per-user base
// association only after an explicit choice in the installer.
func UpdateRegistryAssociation(settings *AppSettings) error {
	if settings != nil && !settings.UprojectAssociated && settings.PrevUprojectCommand == "" {
		return nil
	}
	if err := updateRegistryAssociationAt(settings, "Software\\Classes"); err != nil {
		return err
	}
	selfinstall.NotifyAssociationChanged()
	return nil
}
func registryDefault(path string) (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, path, registry.QUERY_VALUE)
	if err == registry.ErrNotExist {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer key.Close()
	value, _, err := key.GetStringValue("")
	if err == registry.ErrNotExist {
		return "", nil
	}
	return value, err
}
func setRegistryDefault(path, value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer key.Close()
	return key.SetStringValue("", value)
}
func updateRegistryAssociationAt(settings *AppSettings, classesRoot string) error {
	if settings == nil {
		return fmt.Errorf("installer settings are unavailable")
	}
	path := classesRoot + "\\.uproject"
	current, err := registryDefault(path)
	if err != nil {
		return fmt.Errorf("read current file association: %w", err)
	}
	if settings.UprojectAssociated {
		executable := NativeExecutablePath(settings)
		if info, err := os.Stat(executable); !filepath.IsAbs(executable) || err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("install Gorgeous Installer for this user before registering its file association")
		}
		if settings.PrevUprojectCommand != "" && current != installerProgID {
			// A later application choice wins over an unrelated settings save.
			settings.PrevUprojectCommand = ""
			settings.UprojectAssociated = false
			return nil
		}
		previous := settings.PrevUprojectCommand
		if previous == "" {
			previous = current
			if current == "" || current == installerProgID {
				previous = "Unreal.ProjectFile"
			}
		}
		if err := setRegistryDefault(classesRoot+"\\"+installerProgID+"\\shell\\open\\command", selfinstall.ProjectOpenCommand(executable)); err != nil {
			return err
		}
		if err := setRegistryDefault(path, installerProgID); err != nil {
			return err
		}
		settings.PrevUprojectCommand = previous
		return nil
	}
	if settings.PrevUprojectCommand != "" {
		// Another application or the user may have changed it since our opt-in.
		if current == installerProgID {
			if err := setRegistryDefault(path, settings.PrevUprojectCommand); err != nil {
				return err
			}
		}
		settings.PrevUprojectCommand = ""
	}
	return nil
}
