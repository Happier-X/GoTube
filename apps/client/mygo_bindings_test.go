package main

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

func newTestUI(t *testing.T, view func(), width, height float32) *ui.Tester {
	tt := ui.NewTester(view, width, height)
	t.Cleanup(func() { checkUIBindings(t, tt) })
	return tt
}

func checkUIBindings(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if reads := tt.Untracked(); len(reads) > 0 {
		t.Errorf("untracked reads: %v", reads)
	}
	if writes := tt.OwnedWrites(); len(writes) > 0 {
		t.Errorf("writes inside owned scopes: %v", writes)
	}
	if stores := tt.StoreWrites(); len(stores) > 0 {
		t.Errorf("store writes outside Update: %v", stores)
	}
	if effects := tt.StaticEffects(); len(effects) > 0 {
		t.Errorf("static effects: %v", effects)
	}
}

func TestUIWrapperSmoke(t *testing.T) {
	tt := newTestUI(t, func() { ui.Text("ok") }, 320, 480)
	defer tt.Close()
	if !tt.HasText("ok") {
		t.Fatal(tt.Texts())
	}
	checkUIBindings(t, tt)
}
