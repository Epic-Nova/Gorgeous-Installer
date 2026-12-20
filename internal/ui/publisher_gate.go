//go:build cgo

package ui

import (
	"context"
	"fyne.io/fyne/v2"
)

func (g *GUIApp) unlockPublisher() {
	g.publisherContext, g.revokePublisher = context.WithCancel(context.Background())
}

func (g *GUIApp) lockPublisher(win fyne.Window, active bool) {
	if g.revokePublisher != nil {
		g.revokePublisher()
	}
	if g.stopDelivery != nil {
		g.stopDelivery()
	}
	if g.releaseBrowser != nil {
		g.releaseBrowser.clear()
	}
	if !active {
		return
	}
	stack := win.Canvas().Overlays()
	for stack.Top() != nil {
		stack.Remove(stack.Top())
	}
	if g.modalLayer != nil {
		g.modalLayer.RemoveAll()
	}
}

// The GUI thread owns this state. A profile is a pending destination, never
// permission to create a privileged panel or read the profile from disk.
type publisherGate struct {
	unlocked, initialized, pendingProfile bool
}

func (g *publisherGate) allows(id panelID) bool {
	return g.unlocked || id != panelPublisher && id != panelPrepare
}

func (g *publisherGate) update(allowed bool, create, openProfile, lock func()) {
	if allowed == g.unlocked {
		return
	}
	g.unlocked = allowed
	if !allowed {
		lock()
		return
	}
	if !g.initialized {
		create()
		g.initialized = true
	}
	if g.pendingProfile {
		g.pendingProfile = false
		openProfile()
	}
}
