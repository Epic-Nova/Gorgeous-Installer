// Package publisheraccess keeps local preparation behind the Publisher gate.
// Remote operations additionally require a PIV signature verified by the API.
package publisheraccess

import "gorgeous-installer/internal/settings"

func Enabled(s *settings.AppSettings) bool {
	if s == nil {
		return false
	}
	if s.InstalledNatively {
		return s.BinDevMode
	}
	return s.DevMode
}

func Ready() bool {
	cfg, err := settings.LoadSettings()
	return err == nil && Enabled(cfg) && connected()
}
