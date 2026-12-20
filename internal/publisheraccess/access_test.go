package publisheraccess

import (
	"gorgeous-installer/internal/settings"
	"testing"
)

func TestPublisherGateUsesCurrentInstallMode(t *testing.T) {
	if Enabled(nil) {
		t.Error("empty settings unlocked publisher")
	}
	for _, native := range []bool{false, true} {
		for _, portableDev := range []bool{false, true} {
			for _, installedDev := range []bool{false, true} {
				s := &settings.AppSettings{InstalledNatively: native, DevMode: portableDev, BinDevMode: installedDev}
				if Enabled(s) != (native && installedDev || !native && portableDev) {
					t.Errorf("mode mismatch for %v %v %v", native, portableDev, installedDev)
				}
			}
		}
	}
}
