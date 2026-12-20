//go:build cgo

package ui

import (
	"image/color"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
)

// Keep native inputs readable against the installer's fixed dark surfaces,
// including on desktops that use light operating-system colors.
type publisherTheme struct{ fyne.Theme }

var releaseAccent = color.NRGBA{R: 96, G: 222, B: 236, A: 255}

func (t publisherTheme) Color(name fyne.ThemeColorName, _ fyne.ThemeVariant) color.Color {
	switch name {
	case theme.ColorNameBackground:
		return gtBg0
	case theme.ColorNameDisabledButton:
		return gtBg1
	case theme.ColorNameButton, theme.ColorNameHeaderBackground:
		return gtBg2
	case theme.ColorNameForeground:
		return gtTextPrimary
	case theme.ColorNameForegroundOnPrimary, theme.ColorNameInputBackground:
		return gtSidebar
	case theme.ColorNameDisabled, theme.ColorNamePlaceHolder:
		return gtTextSecondary
	case theme.ColorNamePrimary, theme.ColorNameFocus, theme.ColorNameHyperlink:
		return releaseAccent
	case theme.ColorNameSeparator, theme.ColorNameInputBorder:
		return gtBg3
	case theme.ColorNameScrollBar:
		return withAlpha(releaseAccent, 120)
	case theme.ColorNameSelection:
		return gtBg4
	case theme.ColorNameHover:
		return withAlpha(releaseAccent, 30)
	}
	return t.Theme.Color(name, theme.VariantDark)
}

func (t publisherTheme) Size(name fyne.ThemeSizeName) float32 {
	switch name {
	case theme.SizeNameInputRadius, theme.SizeNameSelectionRadius:
		return 8
	case theme.SizeNameInputBorder:
		return 1
	}
	return t.Theme.Size(name)
}

func publisherSurface(content fyne.CanvasObject) *container.ThemeOverride {
	return container.NewThemeOverride(content, publisherTheme{theme.DarkTheme()})
}
