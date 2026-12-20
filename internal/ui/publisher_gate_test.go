//go:build cgo

package ui

import (
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"
	"testing"
)

func TestPublisherLockRemovesStackedOverlaysOnlyInPublisher(t *testing.T) {
	app := test.NewApp()
	defer app.Quit()
	win := app.NewWindow("Gate")
	defer win.Close()
	g := GUIApp{}
	stack := win.Canvas().Overlays()
	for _, active := range []bool{false, true} {
		g.unlockPublisher()
		ctx := g.publisherContext
		stack.Add(widget.NewLabel("Confirm"))
		stack.Add(widget.NewLabel("File picker"))
		g.lockPublisher(win, active)
		if ctx.Err() == nil {
			t.Fatal("session remained authorized")
		}
		if active && stack.Top() != nil || !active && len(stack.List()) != 2 {
			t.Fatalf("active=%v overlays=%d", active, len(stack.List()))
		}
		for stack.Top() != nil {
			stack.Remove(stack.Top())
		}
	}
}

func TestProfileRequiresPublisherUnlockBeforeLoadAndNavigation(t *testing.T) {
	for _, pending := range []bool{false, true} {
		g := publisherGate{pendingProfile: pending}
		var create, open, lock int
		update := func(ok bool) {
			g.update(ok, func() { create++ }, func() { open++ }, func() { lock++ })
			if g.allows(panelPrepare) != ok || g.allows(panelPublisher) != ok || !g.allows(panelInstaller) {
				t.Fatalf("bad gate: %+v", g)
			}
		}
		update(false)
		if create+open+lock != 0 {
			t.Fatal("locked panel initialized")
		}
		update(true)
		update(true)
		update(false)
		update(true)
		if create != 1 || lock != 1 || pending && open != 1 || !pending && open != 0 {
			t.Fatalf("create=%d open=%d lock=%d", create, open, lock)
		}
	}
}
