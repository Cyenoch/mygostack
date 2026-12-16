package selection_test

import (
	"slices"
	"testing"

	"github.com/Cyenoch/mygostack/selection"
	"github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestZeroValueKeyDisambiguation(t *testing.T) {
	t.Run("int key 0", func(t *testing.T) {
		sel := selection.New[int]()
		sel.Sync([]int{0, 1, 2})

		if k, ok := sel.Focused(); ok || k != 0 {
			t.Fatalf("initial Focused() = (%d, %v), want (0, false)", k, ok)
		}
		if sel.IsFocused(0) || sel.IsFocused(1) {
			t.Fatal("expected IsFocused(0) and IsFocused(1) to be false initially")
		}

		if !sel.Focus(0) {
			t.Fatal("Focus(0) returned false, want true")
		}
		if k, ok := sel.Focused(); !ok || k != 0 {
			t.Fatalf("after Focus(0), Focused() = (%d, %v), want (0, true)", k, ok)
		}
		if !sel.IsFocused(0) || sel.IsFocused(1) {
			t.Fatalf("after Focus(0), IsFocused(0)=%v IsFocused(1)=%v", sel.IsFocused(0), sel.IsFocused(1))
		}

		sel.Click(0, 0)
		if !sel.IsSelected(0) || !sel.IsFocused(0) {
			t.Fatal("expected key 0 to be selected and focused after Click(0, 0)")
		}

		// Disappear key 0 with RepairClear -> focus must clear even though focusSig held 0.
		selClear := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})
		selClear.Sync([]int{0, 1, 2})
		selClear.Focus(0)
		if !selClear.IsFocused(0) {
			t.Fatal("expected key 0 focused before removal")
		}
		selClear.Sync([]int{1, 2})
		if k, ok := selClear.Focused(); ok {
			t.Fatalf("after removing key 0 with RepairClear, Focused() = (%d, %v), want (_, false)", k, ok)
		}
		if selClear.IsFocused(0) || selClear.IsFocused(1) {
			t.Fatal("expected no item focused after RepairClear")
		}
	})

	t.Run("string empty key", func(t *testing.T) {
		sel := selection.New[string]()
		sel.Sync([]string{"", "a", "b"})

		if k, ok := sel.Focused(); ok || k != "" {
			t.Fatalf("initial Focused() = (%q, %v), want (\"\", false)", k, ok)
		}
		if sel.IsFocused("") {
			t.Fatal("expected empty string key not focused initially")
		}

		sel.Click("", 0)
		if k, ok := sel.Focused(); !ok || k != "" {
			t.Fatalf("after Click(\"\"), Focused() = (%q, %v), want (\"\", true)", k, ok)
		}
		if !sel.IsFocused("") || !sel.IsSelected("") {
			t.Fatal("expected empty string key to be both focused and selected")
		}
	})
}

func TestClickAndModifiersAndDisabledSkipping(t *testing.T) {
	sel := selection.New[int]()
	// 0: enabled, 1: disabled, 2: enabled, 3: disabled, 4: enabled, 5: enabled
	sel.SyncDisabled([]int{0, 1, 2, 3, 4, 5}, func(_ int, k int) bool {
		return k == 1 || k == 3
	})

	// Clicking disabled or unknown item does nothing.
	sel.Click(1, 0)
	sel.Click(99, 0)
	if sel.Count() != 0 {
		t.Fatalf("Count() = %d, want 0 after clicking disabled/unknown", sel.Count())
	}
	if _, ok := sel.Focused(); ok {
		t.Fatal("expected no focus after clicking disabled/unknown")
	}

	// Plain click selects 0.
	sel.Click(0, 0)
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0})

	// Shift+click to 4 selects enabled items in [0..4] -> {0, 2, 4}.
	sel.Click(4, ui.Shift)
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0, 2, 4})
	if k, ok := sel.Focused(); !ok || k != 4 {
		t.Fatalf("Focused() = (%d, %v), want (4, true)", k, ok)
	}

	// Shift+click shrink back to 2 -> {0, 2}.
	sel.Click(2, ui.Shift)
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0, 2})

	// Cmd+click on 5 adds 5 without dropping {0, 2}, moves anchor to 5.
	sel.Click(5, ui.Cmd)
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0, 2, 5})

	// Cmd+Shift+click on 4 extends from anchor 5 -> {4, 5} while keeping {0, 2}.
	sel.Click(4, ui.Cmd|ui.Shift)
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0, 2, 4, 5})

	// Cmd+click toggles 2 off.
	sel.Click(2, ui.Cmd)
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0, 4, 5})
}

func TestModesSingleAndNone(t *testing.T) {
	t.Run("Single mode", func(t *testing.T) {
		sel := selection.New[int](selection.Options{Mode: selection.Single})
		sel.Sync([]int{10, 20, 30})

		sel.Click(10, 0)
		sel.Click(30, ui.Shift)
		assertSliceEqual(t, sel.SelectedInOrder(), []int{30})

		sel.Click(20, ui.Cmd)
		assertSliceEqual(t, sel.SelectedInOrder(), []int{20})

		sel.Select(10, 30)
		assertSliceEqual(t, sel.SelectedInOrder(), []int{30})

		sel.SelectRange(10, 20)
		assertSliceEqual(t, sel.SelectedInOrder(), []int{20})

		sel.SelectAll()
		assertSliceEqual(t, sel.SelectedInOrder(), []int{20})

		sel.ToggleAllVisible()
		assertSliceEqual(t, sel.SelectedInOrder(), []int{20})

		if sel.HandleKey(ui.KeyEvent{Key: ui.KeyA, Mods: ui.Cmd}) {
			t.Fatal("Cmd+A should return false in Single mode")
		}

		// Toggle same item off when DisallowEmpty is false.
		sel.Toggle(20)
		if sel.Count() != 0 {
			t.Fatalf("Count() = %d, want 0 after Toggle(20)", sel.Count())
		}
	})

	t.Run("None mode", func(t *testing.T) {
		sel := selection.New[int](selection.Options{Mode: selection.None, DisallowEmpty: true})
		sel.Sync([]int{1, 2, 3})

		sel.Click(1, 0)
		sel.Select(2, 3)
		sel.SelectAll()
		if sel.Count() != 0 {
			t.Fatalf("Count() = %d, want 0 in Mode None", sel.Count())
		}
		if k, ok := sel.Focused(); !ok || k != 1 {
			t.Fatalf("Focused() = (%d, %v), want (1, true)", k, ok)
		}
		if !sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown}) {
			t.Fatal("Down should move focus in Mode None")
		}
		if k, ok := sel.Focused(); !ok || k != 2 {
			t.Fatalf("after Down, Focused() = (%d, %v), want (2, true)", k, ok)
		}
		if sel.Count() != 0 {
			t.Fatalf("Count() = %d, want 0 after Down in Mode None", sel.Count())
		}
		if sel.HandleKey(ui.KeyEvent{Key: ui.KeySpace}) {
			t.Fatal("Space should return false in Mode None")
		}
	})
}

func TestReplace(t *testing.T) {
	for _, tc := range []struct {
		mode selection.Mode
		want []int
	}{
		{selection.None, nil},
		{selection.Single, []int{3}},
		{selection.Multiple, []int{0, 3}},
	} {
		t.Run(tc.mode.String(), func(t *testing.T) {
			sel := selection.New[int](selection.Options{Mode: tc.mode})
			sel.SyncDisabled([]int{0, 1, 2, 3, 4}, func(_, k int) bool { return k == 2 })
			sel.SelectOnly(1)
			sel.Replace(9, 2, 3, 0, 3)
			assertSliceEqual(t, sel.SelectedInOrder(), tc.want)
			if sel.Count() != len(tc.want) || !sel.IsFocused(1) {
				t.Fatalf("unexpected count %d or focus after replacement", sel.Count())
			}
			if tc.mode == selection.Multiple {
				sel.Click(4, ui.Shift)
				if !sel.IsSelected(3) || !sel.IsSelected(4) || sel.IsSelected(1) {
					t.Fatal("range should start at first valid replacement key")
				}
			}
			sel.Replace(2, 9)
			if sel.Count() != 0 {
				t.Fatal("all invalid keys should leave an empty selection")
			}
		})
	}
}

func TestReplaceNotifiesOnlyChangedKeys(t *testing.T) {
	sel := selection.New[int]()
	sel.Sync([]int{1, 2, 3, 4, 5})
	sel.Replace(1, 2)
	var rows [4]int
	var sets int
	tt := ui.NewTester(func() {
		for k := 1; k <= 3; k++ {
			ui.Effect(func() {
				sel.IsSelected(k)
				rows[k]++
			})
		}
		ui.Effect(func() {
			sel.Count()
			sets++
		})
	}, 100, 100)
	rows, sets = [4]int{}, 0
	sel.Replace(2, 1, 2)
	if rows != [4]int{} || sets != 0 {
		t.Errorf("equivalent selection woke rows %v and set %d times", rows, sets)
	}
	rows, sets = [4]int{}, 0
	sel.Replace(2, 3)
	if rows != [4]int{0, 1, 0, 1} || sets != 1 {
		t.Errorf("overlapping selection woke rows %v and set %d times", rows, sets)
	}
	sel.Select(4, 5)
	sel.Click(5, ui.Shift)
	if rows[2] != 0 || rows[3] != 1 {
		t.Errorf("extending selection woke retained rows %v", rows)
	}
	assertNoDiagnostics(t, tt)
}

func TestReplaceAfterNativeSelection(t *testing.T) {
	sel := selection.New[int](selection.Options{Prune: selection.KeepMissing})
	sel.Sync([]int{1, 2, 3})
	sel.Replace(1, 2)
	sel.Set().Replace(2, 3)
	sel.Sync([]int{1, 2})
	sel.Replace(2, 1)
	if sel.Count() != 2 || !sel.IsSelected(1) || !sel.IsSelected(2) {
		t.Fatalf("replacement after native edit kept stale keys: %v", sel.Set().PeekKeys())
	}
	sel.Set().Add(99)
	sel.Replace(2)
	if sel.Count() != 1 || !sel.IsSelected(2) {
		t.Fatalf("replacement kept an externally inserted off-list key: %v", sel.Set().PeekKeys())
	}
}

func TestReplaceDisallowEmpty(t *testing.T) {
	sel := selection.New[int](selection.Options{DisallowEmpty: true})
	sel.Sync([]int{1, 2, 3})
	sel.Replace(3)
	sel.Replace()
	assertSliceEqual(t, sel.SelectedInOrder(), []int{3})
	sel.Replace(9)
	assertSliceEqual(t, sel.SelectedInOrder(), []int{3})
}

func TestKeyboard1DNavigationAndSelection(t *testing.T) {
	sel := selection.New[int](selection.Options{PageSize: 3, Wrap: false})
	sel.SyncDisabled([]int{0, 1, 2, 3, 4, 5, 6}, func(_ int, k int) bool {
		return k == 1 || k == 5
	})

	// Left/Right are ignored in 1D mode.
	if sel.HandleKey(ui.KeyEvent{Key: ui.KeyLeft}) || sel.HandleKey(ui.KeyEvent{Key: ui.KeyRight}) {
		t.Fatal("Left/Right should not be consumed in 1D mode")
	}

	// Down from no focus selects first enabled (0).
	if !sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown}) {
		t.Fatal("Down failed")
	}
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0})

	// Down skips disabled 1 -> lands on 2.
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown})
	assertSliceEqual(t, sel.SelectedInOrder(), []int{2})

	// Shift+Down extends to 3, then Shift+Down extends to 4.
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown, Mods: ui.Shift})
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown, Mods: ui.Shift})
	assertSliceEqual(t, sel.SelectedInOrder(), []int{2, 3, 4})

	// PageDown from index 4 (+3 -> index 7 clamped to lastEnabled = 6).
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyPageDown})
	assertSliceEqual(t, sel.SelectedInOrder(), []int{6})

	// PageUp from index 6 (-3 -> index 3).
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyPageUp})
	assertSliceEqual(t, sel.SelectedInOrder(), []int{3})

	// End -> 6, Home -> 0.
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyEnd})
	assertSliceEqual(t, sel.SelectedInOrder(), []int{6})
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyHome})
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0})

	// MoveFocus(1, false) moves focus to 2 without clearing selection {0}.
	if !sel.MoveFocus(1, false) {
		t.Fatal("MoveFocus(1, false) returned false")
	}
	if k, ok := sel.Focused(); !ok || k != 2 {
		t.Fatalf("Focused() = (%d, %v), want (2, true)", k, ok)
	}
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0})

	// Space toggles focused item (2) on -> {0, 2}.
	if !sel.HandleKey(ui.KeyEvent{Key: ui.KeySpace}) {
		t.Fatal("Space failed")
	}
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0, 2})

	// Cmd+A selects all enabled -> {0, 2, 3, 4, 6}.
	if !sel.HandleKey(ui.KeyEvent{Key: ui.KeyA, Mods: ui.Cmd}) {
		t.Fatal("Cmd+A failed")
	}
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0, 2, 3, 4, 6})

	// Esc clears selection and returns true; second Esc returns false.
	if !sel.HandleKey(ui.KeyEvent{Key: ui.KeyEscape}) {
		t.Fatal("first Esc should return true")
	}
	if sel.Count() != 0 {
		t.Fatalf("Count() = %d, want 0 after Esc", sel.Count())
	}
	if sel.HandleKey(ui.KeyEvent{Key: ui.KeyEscape}) {
		t.Fatal("second Esc on empty selection should return false")
	}
}

func TestCtrlModifierMatchesPlatformCmd(t *testing.T) {
	sel := selection.New[int]()
	sel.Sync([]int{0, 1, 2})
	sel.Click(0, 0)

	wantHandled := ui.Cmd == ui.Ctrl
	gotDown := sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown, Mods: ui.Ctrl})
	if gotDown != wantHandled {
		t.Fatalf("Ctrl+Down handled=%v, want %v (ui.Cmd==ui.Ctrl is %v)", gotDown, wantHandled, ui.Cmd == ui.Ctrl)
	}
	gotSpace := sel.HandleKey(ui.KeyEvent{Key: ui.KeySpace, Mods: ui.Ctrl})
	if gotSpace != wantHandled {
		t.Fatalf("Ctrl+Space handled=%v, want %v", gotSpace, wantHandled)
	}
}

func TestKeyboard2DGridAndWrap(t *testing.T) {
	// Grid 3 columns, 5 items:
	// [0] [1] [2]
	// [3] [4]
	sel := selection.New[int](selection.Options{
		Columns:  3,
		PageSize: 6,
		Wrap:     false,
	})
	sel.Sync([]int{0, 1, 2, 3, 4})
	sel.Click(0, 0)

	// Right -> 1, Right -> 2.
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyRight})
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyRight})
	if k, _ := sel.Focused(); k != 2 {
		t.Fatalf("after 2x Right, focused = %d, want 2", k)
	}

	// Down from col 2 in partial grid lands on last item (4).
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown})
	if k, _ := sel.Focused(); k != 4 {
		t.Fatalf("Down from 2 landed on %d, want 4", k)
	}

	// Left -> 3, Up -> 0.
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyLeft})
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyUp})
	if k, _ := sel.Focused(); k != 0 {
		t.Fatalf("after Left+Up, focused = %d, want 0", k)
	}

	// Shift+Down extends range [0..3].
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown, Mods: ui.Shift})
	assertSliceEqual(t, sel.SelectedInOrder(), []int{0, 1, 2, 3})

	// Dynamic SetColumns(2):
	// [0] [1]
	// [2] [3]
	// [4]
	sel.SetColumns(2)
	sel.Click(0, 0)
	sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown})
	if k, _ := sel.Focused(); k != 2 {
		t.Fatalf("after SetColumns(2) and Down from 0, focused = %d, want 2", k)
	}

	// Wrap enabled in 2D grid.
	wrapSel := selection.New[int](selection.Options{Columns: 3, Wrap: true})
	wrapSel.Sync([]int{0, 1, 2, 3, 4})
	wrapSel.Focus(0)
	wrapSel.MoveFocus(-1, false)
	if k, _ := wrapSel.Focused(); k != 4 {
		t.Fatalf("Wrap MoveFocus(-1) from 0 = %d, want 4", k)
	}
	wrapSel.MoveFocus(1, false)
	if k, _ := wrapSel.Focused(); k != 0 {
		t.Fatalf("Wrap MoveFocus(+1) from 4 = %d, want 0", k)
	}
	// Up from 1 with Wrap goes to 4.
	wrapSel.Click(1, 0)
	wrapSel.HandleKey(ui.KeyEvent{Key: ui.KeyUp})
	if k, _ := wrapSel.Focused(); k != 4 {
		t.Fatalf("Wrap Up from 1 = %d, want 4", k)
	}
}

func TestPrunePolicyAndCheckState(t *testing.T) {
	t.Run("PruneMissing drops deleted/filtered keys", func(t *testing.T) {
		sel := selection.New[int](selection.Options{Prune: selection.PruneMissing})
		sel.Sync([]int{1, 2, 3, 4})
		sel.Select(1, 3)
		if sel.CheckState() != selection.Indeterminate {
			t.Fatalf("CheckState = %v, want Indeterminate", sel.CheckState())
		}
		// Filter out 1 and 4.
		sel.Sync([]int{2, 3})
		if sel.Count() != 1 || sel.VisibleSelectedCount() != 1 {
			t.Fatalf("Count=%d Visible=%d, want 1, 1", sel.Count(), sel.VisibleSelectedCount())
		}
		if sel.IsSelected(1) {
			t.Fatal("expected key 1 to be pruned")
		}
		// Unfilter: key 1 stays pruned.
		sel.Sync([]int{1, 2, 3, 4})
		assertSliceEqual(t, sel.SelectedInOrder(), []int{3})
	})

	t.Run("KeepMissing preserves hidden keys and tri-state CheckState", func(t *testing.T) {
		sel := selection.New[int](selection.Options{Prune: selection.KeepMissing})
		sel.Sync([]int{1, 2, 3, 4})
		sel.Select(1, 3)

		// Filter to {2, 4} (item 4 disabled): visible enabled = {2}, visible selected = 0.
		sel.SyncDisabled([]int{2, 4}, func(_ int, k int) bool { return k == 4 })
		if sel.Count() != 2 {
			t.Fatalf("Count() = %d, want 2 (retained off-list keys)", sel.Count())
		}
		if sel.VisibleSelectedCount() != 0 {
			t.Fatalf("VisibleSelectedCount() = %d, want 0", sel.VisibleSelectedCount())
		}
		if sel.CheckState() != selection.Unchecked {
			t.Fatalf("CheckState() = %v, want Unchecked", sel.CheckState())
		}

		// SelectAll only adds visible enabled {2}, preserving off-list {1, 3}.
		sel.SelectAll()
		if sel.Count() != 3 {
			t.Fatalf("Count() = %d, want 3", sel.Count())
		}
		if sel.CheckState() != selection.Checked {
			t.Fatalf("CheckState() = %v, want Checked", sel.CheckState())
		}

		// ToggleAllVisible unchecks visible {2}, still keeping {1, 3}.
		sel.ToggleAllVisible()
		if sel.Count() != 2 || sel.CheckState() != selection.Unchecked {
			t.Fatalf("after ToggleAllVisible: Count=%d CheckState=%v", sel.Count(), sel.CheckState())
		}

		// Clear filter -> {1, 3} reappear in SelectedInOrder.
		sel.Sync([]int{1, 2, 3, 4})
		assertSliceEqual(t, sel.SelectedInOrder(), []int{1, 3})
		if sel.CheckState() != selection.Indeterminate {
			t.Fatalf("CheckState() = %v, want Indeterminate", sel.CheckState())
		}

		// ToggleAllVisible from Indeterminate selects all 4 -> Checked.
		sel.ToggleAllVisible()
		if sel.CheckState() != selection.Checked || sel.Count() != 4 {
			t.Fatalf("after ToggleAllVisible from Indeterminate: Count=%d CheckState=%v", sel.Count(), sel.CheckState())
		}
	})

	t.Run("Steady Sync prunes externally injected invalid keys", func(t *testing.T) {
		sel := selection.New[int]()
		keys := []int{0, 1, 2}
		disFn := func(_ int, k int) bool { return k == 1 }
		sel.SyncDisabled(keys, disFn)

		// External injection directly into Set().
		sel.Set().Add(1)
		sel.Set().Add(99)
		sel.SyncDisabled(keys, disFn)
		if sel.IsSelected(1) || sel.IsSelected(99) || sel.Count() != 0 {
			t.Fatalf("steady Sync failed to prune externally injected keys: count=%d", sel.Count())
		}
	})

	t.Run("DisallowEmpty + KeepMissing contract consistency", func(t *testing.T) {
		sel := selection.New[int](selection.Options{
			Prune:         selection.KeepMissing,
			DisallowEmpty: true,
		})
		sel.Sync([]int{1, 2, 10, 20})
		sel.Select(1, 2)

		// Filter to {10, 20}: off-list {1, 2} are kept AND >= 1 visible item (10) is selected.
		sel.Sync([]int{10, 20})
		assertSliceEqual(t, sel.SelectedInOrder(), []int{10})

		// Deselecting off-list keys {1, 2} succeeds freely while visible 10 stays protected.
		sel.Deselect(1, 2, 10)
		if sel.IsSelected(1) || sel.IsSelected(2) {
			t.Fatal("expected off-list keys 1 and 2 to be deselected")
		}
		assertSliceEqual(t, sel.SelectedInOrder(), []int{10})
	})

	t.Run("Single + KeepMissing + DisallowEmpty preserves Single invariant", func(t *testing.T) {
		sel := selection.New[int](selection.Options{
			Mode:          selection.Single,
			Prune:         selection.KeepMissing,
			DisallowEmpty: true,
		})
		sel.Sync([]int{1, 2})
		assertSliceEqual(t, sel.SelectedInOrder(), []int{1})

		// Filtering out 1 must replace selection with 2 (never leaving Count() == 2 in Single mode).
		sel.Sync([]int{2})
		if sel.Count() != 1 {
			t.Fatalf("Count() = %d, want 1 in Single mode (keys=%v)", sel.Count(), sel.Set().PeekKeys())
		}
		assertSliceEqual(t, sel.SelectedInOrder(), []int{2})
	})
}

func TestDuplicateKeysDeduplicated(t *testing.T) {
	sel := selection.New[int]()
	sel.Sync([]int{1, 1, 2})

	if !sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown}) {
		t.Fatal("first Down failed")
	}
	if k, _ := sel.Focused(); k != 1 {
		t.Fatalf("first Down focused = %d, want 1", k)
	}
	if !sel.HandleKey(ui.KeyEvent{Key: ui.KeyDown}) {
		t.Fatal("second Down failed")
	}
	if k, _ := sel.Focused(); k != 2 {
		t.Fatalf("second Down focused = %d, want 2 (duplicate key 1 should be deduplicated)", k)
	}

	// First occurrence disabled must stay disabled (not shadowed by duplicate at idx 1).
	sel2 := selection.New[int]()
	sel2.SyncDisabled([]int{1, 1, 2}, func(i, _ int) bool { return i == 0 })
	sel2.HandleKey(ui.KeyEvent{Key: ui.KeyDown})
	if k, _ := sel2.Focused(); k != 2 {
		t.Fatalf("Down landed on %d, want 2 (first occurrence of 1 was disabled)", k)
	}
	if sel2.Count() != 1 || sel2.VisibleSelectedCount() != 1 || sel2.CheckState() != selection.Checked {
		t.Fatalf("inconsistent counts after duplicate SyncDisabled: count=%d vis=%d check=%v",
			sel2.Count(), sel2.VisibleSelectedCount(), sel2.CheckState())
	}
}

func TestReset(t *testing.T) {
	sel := selection.New[int](selection.Options{Prune: selection.KeepMissing})
	sel.Sync([]int{0, 1, 2, 3})
	sel.SelectOnly(0)
	sel.Select(3)
	sel.Reset([]int{0, 1, 2})
	if k, ok := sel.Focused(); ok || k != 0 || sel.FocusSignal().Peek() != 0 || sel.Count() != 0 {
		t.Fatalf("reset kept focus (%d, %v) or selection %v", k, ok, sel.Set().PeekKeys())
	}
	sel.Click(2, ui.Shift)
	assertSliceEqual(t, sel.SelectedInOrder(), []int{2})
	sel.Reset(nil)
	if _, ok := sel.Focused(); ok || sel.FocusSignal().Peek() != 0 || sel.Count() != 0 || sel.Focus(2) {
		t.Fatal("empty reset retained rows, focus or selection")
	}
}

func TestResetDisallowEmptyIsAtomic(t *testing.T) {
	sel := selection.New[int](selection.Options{DisallowEmpty: true})
	sel.Sync([]int{1, 2})
	sel.SelectOnly(2)
	type state struct {
		focus, count, visible int
		focused, first        bool
	}
	var seen []state
	tt := ui.NewTester(func() {
		ui.Watch(func() state {
			k, ok := sel.Focused()
			return state{k, sel.Count(), sel.VisibleSelectedCount(), ok, sel.IsSelected(3)}
		}, func(s, _ state) { seen = append(seen, s) })
	}, 100, 100)
	seen = nil
	sel.Reset([]int{3, 2, 4})
	assertSliceEqual(t, seen, []state{{count: 1, visible: 1, first: true}})
	sel.Reset(nil)
	if sel.Count() != 0 {
		t.Fatal("DisallowEmpty kept a key on an empty list")
	}
	assertNoDiagnostics(t, tt)
}

func TestReplaceAndResetList(t *testing.T) {
	items := ui.NewSignalFunc([]string{"a", "b"}, nil)
	sel := selection.New[string]()
	tt := ui.NewTester(func() {
		ui.WatchFunc(items.Get, func(keys, _ []string) { sel.Reset(keys) }, nil)
		ui.List(items, func(k string) string { return k }, func(k string, row ui.ListRow) {
			ui.Text(func() string {
				if row.Selected() {
					return "*" + k
				}
				return k
			})
		}).SelectMany(sel.Set()).Select(sel.FocusSignal()).Style(style.Grow(1))
	}, 200, 100)
	if err := tt.Click("b"); err != nil {
		t.Fatal(err)
	}
	sel.Replace("a")
	tt.Frame()
	if !tt.HasExactText("*a") || !tt.HasExactText("b") || !sel.IsFocused("b") {
		t.Fatalf("replacement did not preserve native focus: %v", tt.Texts())
	}
	items.Set([]string{"b", "a", "c"})
	tt.Frame()
	if _, ok := sel.Focused(); ok || sel.FocusSignal().Peek() != "" || !tt.HasExactText("a") || !tt.HasExactText("c") {
		t.Fatalf("stale list state after reset: %v", tt.Texts())
	}
	assertNoDiagnostics(t, tt)
}

func TestRepairClearResetsFocusSignal(t *testing.T) {
	sel := selection.New[string](selection.Options{FocusRepair: selection.RepairClear})
	keys := []string{"a", "b"}
	sel.Sync(keys)
	sel.Focus("b")
	sel.Sync(keys[:1])
	if k, ok := sel.Focused(); ok || k != "" || sel.IsFocused("b") {
		t.Fatalf("after removal, Focused() = (%q, %v), want no focus", k, ok)
	}
	if k := sel.FocusSignal().Peek(); k != "" {
		t.Errorf("after removal, FocusSignal holds %q, want empty key", k)
	}

	sel.Sync(keys)
	if _, ok := sel.Focused(); ok || sel.IsFocused("b") {
		t.Fatal("restoring b also restored focus")
	}
	sel.Click("b", 0)
	if !sel.IsFocused("b") || sel.FocusSignal().Peek() != "b" {
		t.Fatal("clicking the restored row should focus b")
	}
}

func TestRepairClearSelectionChangesDoNotFocusZero(t *testing.T) {
	sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})
	sel.Sync([]int{0, 1, 2})
	sel.Click(0, 0)
	sel.MoveFocus(1, false)
	sel.Sync([]int{0, 2})
	if _, ok := sel.Focused(); ok || !sel.IsSelected(0) {
		t.Fatal("expected zero selected with no focus after repair")
	}
	sel.Set().Add(2)
	if k, ok := sel.Focused(); ok || sel.IsFocused(0) {
		t.Fatalf("adding 2 to the selection changed focus to (%d, %v)", k, ok)
	}
}

func TestNativeRefocusSelectedZeroAfterRepairClear(t *testing.T) {
	for _, disallowEmpty := range []bool{false, true} {
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear, DisallowEmpty: disallowEmpty})
		items := ui.NewSignalFunc([]int{0, 1, 2}, nil)
		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []int) { sel.Sync(cur) }, nil)
			ui.List(items, func(k int) int { return k }, func(k int, _ ui.ListRow) {
				ui.Textf("row%d", k)
			}).SelectMany(sel.Set()).Select(sel.FocusSignal()).Style(style.Grow(1))
		}, 300, 200)
		if disallowEmpty {
			sel.Click(1, 0)
		} else {
			sel.Click(0, 0)
			sel.MoveFocus(1, false)
		}
		items.Set([]int{0, 2})
		tt.Frame()
		if _, ok := sel.Focused(); ok || !sel.IsSelected(0) {
			t.Fatal("expected zero selected with no focus after repair")
		}
		if err := tt.Click("row0"); err != nil {
			t.Fatal(err)
		}
		if k, ok := sel.Focused(); !ok || k != 0 || !sel.IsFocused(0) {
			t.Errorf("DisallowEmpty=%v: after clicking zero, Focused() = (%d, %v)", disallowEmpty, k, ok)
		}
		assertNoDiagnostics(t, tt)
	}
}

func TestFocusRepairAndDisallowEmpty(t *testing.T) {
	t.Run("RepairClear clears a disabled external focus with zero still visible", func(t *testing.T) {
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})
		keys := []int{0, 1}
		sel.Sync(keys)
		sel.Select(0)
		sel.FocusSignal().Set(1)
		if !sel.IsFocused(1) {
			t.Fatal("external signal write should focus 1")
		}
		sel.SyncDisabled(keys, func(_ int, k int) bool { return k == 1 })
		if k, ok := sel.Focused(); ok || k != 0 || sel.IsFocused(0) || sel.FocusSignal().Peek() != 0 {
			t.Fatalf("after disabling 1, Focused() = (%d, %v), signal = %d", k, ok, sel.FocusSignal().Peek())
		}
		sel.Focus(0)
		if k, ok := sel.Focused(); !ok || k != 0 || !sel.IsFocused(0) {
			t.Fatalf("after focusing zero, Focused() = (%d, %v), want (0, true)", k, ok)
		}
	})

	for _, key := range []string{"a", ""} {
		t.Run("external focus after repair in the same event: "+key, func(t *testing.T) {
			sel := selection.New[string](selection.Options{FocusRepair: selection.RepairClear})
			sel.Sync([]string{key, "b"})
			sel.Focus("b")
			tt := ui.NewTester(func() {
				ui.Shortcut(0, ui.KeyDelete, func() {
					sel.Sync([]string{key})
					sel.FocusSignal().Set(key)
				})
			}, 100, 100)
			tt.Key(0, ui.KeyDelete)
			if k, ok := sel.Focused(); !ok || k != key {
				t.Fatalf("after external write, Focused() = (%q, %v), want (%q, true)", k, ok, key)
			}
		})
	}

	t.Run("RepairNearest moves focus to surviving enabled neighbor", func(t *testing.T) {
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairNearest})
		sel.Sync([]int{10, 20, 30, 40})
		sel.Click(20, 0)

		// Delete 20 -> 30 takes slot 1.
		sel.Sync([]int{10, 30, 40})
		if k, ok := sel.Focused(); !ok || k != 30 {
			t.Fatalf("after deleting 20, Focused() = (%d, %v), want (30, true)", k, ok)
		}

		// Disable 30 -> moves to 40 (next enabled).
		sel.SyncDisabled([]int{10, 30, 40}, func(_ int, k int) bool { return k == 30 })
		if k, ok := sel.Focused(); !ok || k != 40 {
			t.Fatalf("after disabling 30, Focused() = (%d, %v), want (40, true)", k, ok)
		}

		// Delete 40 (last item) -> falls back backward to 10.
		sel.SyncDisabled([]int{10, 30}, func(_ int, k int) bool { return k == 30 })
		if k, ok := sel.Focused(); !ok || k != 10 {
			t.Fatalf("after deleting 40, Focused() = (%d, %v), want (10, true)", k, ok)
		}

		// Empty list clears focus.
		sel.Sync(nil)
		if _, ok := sel.Focused(); ok || sel.FocusSignal().Peek() != 0 {
			t.Fatal("expected focus cleared on empty list")
		}
	})

	t.Run("DisallowEmpty keeps >= 1 enabled item selected and Esc returns accurate bool", func(t *testing.T) {
		sel := selection.New[int](selection.Options{DisallowEmpty: true})
		sel.SyncDisabled([]int{0, 1, 2}, func(_ int, k int) bool { return k == 0 })

		// First enabled item (1) auto-selected.
		assertSliceEqual(t, sel.SelectedInOrder(), []int{1})

		// Move focus to 2 without changing selection, then Esc: preserves {1} and returns false.
		sel.MoveFocus(1, false)
		if sel.HandleKey(ui.KeyEvent{Key: ui.KeyEscape}) {
			t.Fatal("Esc on single item with DisallowEmpty should not mutate or return true")
		}
		assertSliceEqual(t, sel.SelectedInOrder(), []int{1})

		// Attempts to empty single selection must retain 1.
		sel.Deselect(1)
		sel.Toggle(1)
		sel.Clear()
		assertSliceEqual(t, sel.SelectedInOrder(), []int{1})

		// Select 2 as well ({1, 2}), focus on 2 -> Esc reduces to {2} and returns true!
		sel.Select(2)
		sel.Focus(2)
		if !sel.HandleKey(ui.KeyEvent{Key: ui.KeyEscape}) {
			t.Fatal("Esc from {1, 2} with DisallowEmpty changed selection to {2}, want true")
		}
		assertSliceEqual(t, sel.SelectedInOrder(), []int{2})

		// ToggleAllVisible keeps 1 item selected.
		sel.SelectAll()
		sel.ToggleAllVisible()
		if sel.Count() != 1 {
			t.Fatalf("Count() = %d, want 1 after ToggleAllVisible with DisallowEmpty", sel.Count())
		}

		// All disabled -> empties cleanly.
		sel.SyncDisabled([]int{0, 1}, func(int, int) bool { return true })
		if sel.Count() != 0 {
			t.Fatalf("Count() = %d, want 0 when all items disabled", sel.Count())
		}
	})
}

func TestRangeSpanResetOnReorder(t *testing.T) {
	sel := selection.New[int]()
	sel.Sync([]int{0, 1, 2, 3, 4, 5})
	sel.SelectAll()
	sel.Click(2, 0)
	sel.Click(4, ui.Shift) // rangeSpan = +2

	// Re-select all, reorder list -> rangeSpan must reset so Shift+Click does not deselect unrelated keys.
	sel.SelectAll()
	sel.Sync([]int{5, 4, 3, 2, 1, 0})
	sel.Click(4, ui.Shift) // anchor=2 (idx 3), target=4 (idx 1) -> [4, 3, 2]; on macOS must NOT drop 1 or 0!
	if ui.Cmd == ui.Super {
		assertSliceEqual(t, sel.SelectedInOrder(), []int{5, 4, 3, 2, 1, 0})
	} else {
		assertSliceEqual(t, sel.SelectedInOrder(), []int{4, 3, 2})
	}
}

func TestRepairClearListHighlightAndCopy(t *testing.T) {
	keys := []string{"a", "b"}
	items := ui.NewSignalFunc(keys, nil)
	sel := selection.New[string](selection.Options{FocusRepair: selection.RepairClear})
	var copied []string
	tt := ui.NewTester(func() {
		ui.WatchFunc(items.Get, func(cur, _ []string) { sel.Sync(cur) }, nil)
		ui.Shortcut(ui.Cmd, ui.KeyC, func() {
			if k := sel.FocusSignal().Peek(); k != "" {
				copied = append(copied, k)
			}
		})
		ui.List(items, func(k string) string { return k }, func(k string, row ui.ListRow) {
			ui.Text(func() string {
				if row.Selected() {
					return "*" + k
				}
				return k
			})
		}).Select(sel.FocusSignal()).Style(style.Grow(1))
	}, 200, 100)

	if err := tt.Click("b"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasExactText("*b") {
		t.Fatal("clicking b should highlight it")
	}
	tt.Key(ui.Cmd, ui.KeyC)
	assertSliceEqual(t, copied, []string{"b"})
	items.Set(keys[:1])
	tt.Frame()
	tt.Key(ui.Cmd, ui.KeyC)
	if len(copied) != 1 {
		t.Errorf("copy acted on the removed row: %v", copied)
	}
	items.Set(keys)
	tt.Frame()
	if !tt.HasExactText("a") || !tt.HasExactText("b") {
		t.Fatalf("expected both rows without a highlight, got %v", tt.Texts())
	}
	if err := tt.Click("b"); err != nil {
		t.Fatal(err)
	}
	if !sel.IsFocused("b") || !tt.HasExactText("*b") {
		t.Fatal("clicking the restored row should focus and highlight b")
	}
	assertNoDiagnostics(t, tt)
}

func TestIntegrationWithMyGoListAndTester(t *testing.T) {
	type rowItem struct {
		ID       int
		Name     string
		Disabled bool
	}

	items := ui.NewSignalFunc([]rowItem{
		{ID: 0, Name: "Zero"},
		{ID: 1, Name: "One", Disabled: true},
		{ID: 2, Name: "Two"},
		{ID: 3, Name: "Three"},
		{ID: 4, Name: "Four"},
	}, nil)
	sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})

	var checkLabel string
	var focusedKey int
	var hasFocus bool
	focusZero := false
	focusTwo := false

	tt := ui.NewTester(func() {
		ui.WatchFunc(items.Get, func(cur, _ []rowItem) {
			selection.SyncItems(sel, cur, func(it rowItem) int { return it.ID }, func(it rowItem) bool { return it.Disabled })
		}, nil)

		ui.Watch(func() bool { return sel.IsFocused(0) }, func(v, _ bool) { focusZero = v })
		ui.Watch(func() bool { return sel.IsFocused(2) }, func(v, _ bool) { focusTwo = v })
		ui.WatchFunc(func() [2]int {
			k, ok := sel.Focused()
			if !ok {
				return [2]int{0, 0}
			}
			return [2]int{k, 1}
		}, func(v, _ [2]int) {
			focusedKey, hasFocus = v[0], v[1] == 1
		}, nil)

		ui.Column().Style(style.Grow(1)).Children(func() {
			ui.Text(func() string {
				checkLabel = sel.CheckState().String()
				return checkLabel
			})
			ui.List(items, func(it rowItem) int { return it.ID }, func(it rowItem, r ui.ListRow) {
				ui.Row().Children(func() {
					ui.Text(it.Name)
					ui.Text(func() string {
						if sel.IsSelected(it.ID) {
							return "[S]"
						}
						return ""
					})
					ui.Text(func() string {
						if sel.IsFocused(it.ID) {
							return "[F]"
						}
						return ""
					})
				})
			}).SelectMany(sel.Set()).Select(sel.FocusSignal()).Style(style.Grow(1))
		})
	}, 400, 300)

	assertNoDiagnostics(t, tt)
	if checkLabel != "Unchecked" {
		t.Fatalf("initial CheckState = %q, want Unchecked", checkLabel)
	}

	// 1. Click zero-value key "Zero" (0) directly in native ui.List!
	if err := tt.Click("Zero"); err != nil {
		t.Fatalf("Click Zero: %v", err)
	}
	if !sel.IsSelected(0) || !sel.IsFocused(0) || !focusZero || !hasFocus || focusedKey != 0 {
		t.Fatalf("clicking Zero in ui.List failed focus: IsSelected=%v IsFocused=%v focusZero=%v Focused=(%d,%v)",
			sel.IsSelected(0), sel.IsFocused(0), focusZero, focusedKey, hasFocus)
	}

	// 2. Click "Two" (2), then click "Zero" (0) again in native ui.List -> Zero still registers focus!
	if err := tt.Click("Two"); err != nil {
		t.Fatalf("Click Two: %v", err)
	}
	if !focusTwo || focusZero || !hasFocus || focusedKey != 2 {
		t.Fatalf("after Click Two: focusTwo=%v focusZero=%v Focused=(%d,%v)", focusTwo, focusZero, focusedKey, hasFocus)
	}
	if err := tt.Click("Zero"); err != nil {
		t.Fatalf("Click Zero again: %v", err)
	}
	if !focusZero || focusTwo || !hasFocus || focusedKey != 0 {
		t.Fatalf("after Click Zero again: focusZero=%v focusTwo=%v Focused=(%d,%v)", focusZero, focusTwo, focusedKey, hasFocus)
	}

	// 3. Click "Two" in ui.List, then delete "Two" -> RepairClear must update reactive Focused() & IsFocused(2)!
	if err := tt.Click("Two"); err != nil {
		t.Fatalf("Click Two: %v", err)
	}
	items.Set([]rowItem{
		{ID: 0, Name: "Zero"},
		{ID: 1, Name: "One", Disabled: true},
		{ID: 3, Name: "Three"},
		{ID: 4, Name: "Four"},
	})
	tt.Frame()
	if sel.IsSelected(2) || sel.IsFocused(2) || focusTwo || hasFocus {
		t.Fatalf("after deleting Two with RepairClear: IsSelected(2)=%v IsFocused(2)=%v focusTwo=%v hasFocus=%v",
			sel.IsSelected(2), sel.IsFocused(2), focusTwo, hasFocus)
	}
	if _, ok := sel.Focused(); ok {
		t.Fatal("expected Focused() == (_, false) after RepairClear")
	}

	// 4. External ui.List click syncs anchor: Click "Three" (3), then MoveFocus(1, true) -> {3, 4} (not {0..4}).
	if err := tt.Click("Three"); err != nil {
		t.Fatalf("Click Three: %v", err)
	}
	sel.MoveFocus(1, true)
	tt.Frame()
	assertSliceEqual(t, sel.SelectedInOrder(), []int{3, 4})

	// 5. Select all enabled -> CheckState Checked.
	sel.SelectAll()
	tt.Frame()
	if checkLabel != "Checked" {
		t.Fatalf("after SelectAll, CheckState = %q, want Checked", checkLabel)
	}
	assertNoDiagnostics(t, tt)
}

func TestOnKeyFocusTakesTextAndEnterActivation(t *testing.T) {
	sel := selection.New[int]()
	sel.Sync([]int{10, 20, 30})
	sel.Focus(10)

	query := ui.NewSignal("")
	var activated []int

	tt := ui.NewTester(func() {
		ui.Column().OnKey(sel.OnKey(func(k int) {
			activated = append(activated, k)
		})).Children(func() {
			ui.TextInput(query).Label("filter")
			ui.Box().Style(style.Width(100), style.Height(40)).Focusable().Label("list")
		})
	}, 300, 200)

	// Focus TextInput: FocusTakesText() is true, so OnKey must yield.
	if err := tt.Click("filter"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeySpace)
	tt.Key(0, ui.KeyEnter)
	if len(activated) != 0 || sel.Count() != 0 {
		t.Fatalf("OnKey acted while TextInput had focus: activated=%v count=%d", activated, sel.Count())
	}
	if k, ok := sel.Focused(); !ok || k != 10 {
		t.Fatalf("focus moved while TextInput had focus: (%d, %v)", k, ok)
	}

	// Focus list container: FocusTakesText() is false, so OnKey handles navigation & Enter.
	if err := tt.Click("list"); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyEnter)
	if k, ok := sel.Focused(); !ok || k != 20 {
		t.Fatalf("after Down on list, Focused() = (%d, %v), want (20, true)", k, ok)
	}
	assertSliceEqual(t, activated, []int{20})
	assertNoDiagnostics(t, tt)
}

func TestFineGrainedReactivityIsolationAndSingleFlush(t *testing.T) {
	t.Run("O(1) per-row selection and focus wakeups", func(t *testing.T) {
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})
		sel.Sync([]int{0, 1, 2})

		selRuns := make([]int, 3)
		focusRuns := make([]int, 3)

		tt := ui.NewTester(func() {
			for i := range 3 {
				idx := i
				ui.Watch(func() bool { return sel.IsSelected(idx) }, func(bool, bool) {
					selRuns[idx]++
				})
				ui.Watch(func() bool { return sel.IsFocused(idx) }, func(bool, bool) {
					focusRuns[idx]++
				})
			}
		}, 200, 200)

		clear(selRuns)
		clear(focusRuns)

		// Click(0): wakes ONLY row 0 for selection AND ONLY row 0 for focus (O(1) fan-out!).
		sel.Click(0, 0)
		tt.Frame()
		if selRuns[0] != 1 || selRuns[1] != 0 || selRuns[2] != 0 {
			t.Fatalf("after Click(0), selRuns = %v, want [1 0 0]", selRuns)
		}
		if focusRuns[0] != 1 || focusRuns[1] != 0 || focusRuns[2] != 0 {
			t.Fatalf("after Click(0), focusRuns = %v, want [1 0 0]", focusRuns)
		}

		clear(focusRuns)
		// Moving focus from 0 to 1 wakes only row 0 and row 1.
		sel.Focus(1)
		tt.Frame()
		if focusRuns[0] != 1 || focusRuns[1] != 1 || focusRuns[2] != 0 {
			t.Fatalf("after Focus(1), focusRuns = %v, want [1 1 0]", focusRuns)
		}

		clear(focusRuns)
		// RepairClear when 1 is focused wakes ONLY row 1 (not rows 0 or 2).
		sel.Sync([]int{0, 2})
		tt.Frame()
		if focusRuns[0] != 0 || focusRuns[1] != 1 || focusRuns[2] != 0 {
			t.Fatalf("after RepairClear on 1, focusRuns = %v, want [0 1 0]", focusRuns)
		}
		assertNoDiagnostics(t, tt)
	})

	t.Run("Bulk mutations produce single flush for CheckState watcher", func(t *testing.T) {
		const n = 2000
		keys := make([]int, n)
		for i := range n {
			keys[i] = i
		}
		sel := selection.New[int]()
		sel.Sync(keys)

		flushes := 0
		tt := ui.NewTester(func() {
			ui.Watch(sel.CheckState, func(selection.CheckState, selection.CheckState) {
				flushes++
			})
		}, 100, 100)

		flushes = 0
		sel.SelectAll()
		if flushes != 1 {
			t.Fatalf("SelectAll(%d) flushes = %d, want 1", n, flushes)
		}

		flushes = 0
		sel.ToggleAllVisible()
		if flushes != 1 {
			t.Fatalf("ToggleAllVisible(%d) flushes = %d, want 1", n, flushes)
		}

		flushes = 0
		sel.SelectRange(0, n-1)
		if flushes != 1 {
			t.Fatalf("SelectRange(%d) flushes = %d, want 1", n, flushes)
		}

		flushes = 0
		sel.Click(0, 0)
		if flushes != 1 {
			t.Fatalf("Click(0) from %d selected flushes = %d, want 1", n, flushes)
		}

		sel.SelectAll()
		flushes = 0
		sel.Sync(nil)
		if flushes != 1 {
			t.Fatalf("Sync(nil) pruning %d selected flushes = %d, want 1", n, flushes)
		}
		assertNoDiagnostics(t, tt)
	})

	t.Run("Single-to-single replacement is atomic without transient Count==0", func(t *testing.T) {
		sel := selection.New[int](selection.Options{DisallowEmpty: true})
		sel.Sync([]int{0, 1, 2})

		var seenCounts []int
		var seenStates []selection.CheckState
		tt := ui.NewTester(func() {
			ui.Watch(sel.Count, func(v, _ int) {
				seenCounts = append(seenCounts, v)
			})
			ui.Watch(sel.CheckState, func(v, _ selection.CheckState) {
				seenStates = append(seenStates, v)
			})
		}, 100, 100)

		seenCounts = nil
		seenStates = nil
		sel.Replace(2)
		sel.Click(1, 0)
		sel.SelectOnly(2)
		sel.HandleKey(ui.KeyEvent{Key: ui.KeyUp})
		for _, c := range seenCounts {
			if c == 0 {
				t.Fatalf("observed transient Count()==0 during 1->1 selection switch: %v", seenCounts)
			}
		}
		for _, s := range seenStates {
			if s == selection.Unchecked {
				t.Fatalf("observed transient CheckState()==Unchecked during 1->1 selection switch: %v", seenStates)
			}
		}
		assertNoDiagnostics(t, tt)
	})
}

func TestZeroValueKeyWithNativeListBindFocus(t *testing.T) {
	t.Run("0-based int keys single-select", func(t *testing.T) {
		type rowItem struct {
			ID   int
			Name string
		}
		items := ui.NewSignalFunc([]rowItem{
			{ID: 0, Name: "Zero"},
			{ID: 1, Name: "One"},
			{ID: 2, Name: "Two"},
		}, nil)
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})

		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []rowItem) {
				selection.SyncItems(sel, cur, func(it rowItem) int { return it.ID }, nil)
			}, nil)
			ui.List(items, func(it rowItem) int { return it.ID }, func(it rowItem, row ui.ListRow) {
				ui.Text(func() string {
					if row.Selected() {
						return "*" + it.Name
					}
					return it.Name
				})
			}).Select(sel.BindFocus(-1)).Label("list").Style(style.Grow(1))
		}, 300, 200)
		defer tt.Close()
		tt.Frame()

		if k, ok := sel.Focused(); ok || k != 0 || sel.IsFocused(0) {
			t.Fatalf("initial focus = (%d, %v), IsFocused(0)=%v; want unfocused", k, ok, sel.IsFocused(0))
		}
		if tt.HasExactText("*Zero") || !tt.HasExactText("Zero") {
			t.Fatalf("row 0 misfocused on initial mount: texts=%v", tt.Texts())
		}

		if err := tt.Click("Zero"); err != nil {
			t.Fatal(err)
		}
		if k, ok := sel.Focused(); !ok || k != 0 || !sel.IsFocused(0) || !tt.HasExactText("*Zero") {
			t.Fatalf("clicking Zero failed: Focused=(%d,%v) IsFocused(0)=%v texts=%v", k, ok, sel.IsFocused(0), tt.Texts())
		}

		if err := tt.Click("Two"); err != nil {
			t.Fatal(err)
		}
		if !sel.IsFocused(2) || sel.IsFocused(0) || !tt.HasExactText("*Two") || tt.HasExactText("*Zero") {
			t.Fatalf("clicking Two failed: texts=%v", tt.Texts())
		}

		sel.ClearFocus()
		tt.Frame()
		if k, ok := sel.Focused(); ok || sel.IsFocused(2) || tt.HasExactText("*Zero") || tt.HasExactText("*Two") {
			t.Fatalf("ClearFocus misfocused: Focused=(%d,%v) texts=%v", k, ok, tt.Texts())
		}

		// RepairClear removing focused row 0 must not leave row 0 misfocused when re-added.
		sel.Focus(0)
		tt.Frame()
		if !tt.HasExactText("*Zero") {
			t.Fatalf("Focus(0) did not highlight row 0: texts=%v", tt.Texts())
		}
		items.Set([]rowItem{{ID: 1, Name: "One"}, {ID: 2, Name: "Two"}})
		tt.Frame()
		items.Set([]rowItem{{ID: 0, Name: "Zero"}, {ID: 1, Name: "One"}, {ID: 2, Name: "Two"}})
		tt.Frame()
		if _, ok := sel.Focused(); ok || tt.HasExactText("*Zero") {
			t.Fatalf("row 0 misfocused after RepairClear + re-add: texts=%v", tt.Texts())
		}

		// Arrow Down from unfocused state should focus row 0 ("Zero"), not row 1.
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		if k, ok := sel.Focused(); !ok || k != 0 || !tt.HasExactText("*Zero") {
			t.Fatalf("KeyDown from unfocused = (%d, %v), texts=%v; want 0", k, ok, tt.Texts())
		}
		assertNoDiagnostics(t, tt)
	})

	t.Run("0-based int keys multi-select", func(t *testing.T) {
		type rowItem struct {
			ID   int
			Name string
		}
		items := ui.NewSignalFunc([]rowItem{
			{ID: 0, Name: "Zero"},
			{ID: 1, Name: "One"},
			{ID: 2, Name: "Two"},
		}, nil)
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})

		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []rowItem) {
				selection.SyncItems(sel, cur, func(it rowItem) int { return it.ID }, nil)
			}, nil)
			ui.List(items, func(it rowItem) int { return it.ID }, func(it rowItem, row ui.ListRow) {
				ui.Text(it.Name)
			}).SelectMany(sel.Set()).Select(sel.BindFocus(-1)).Style(style.Grow(1))
		}, 300, 200)
		defer tt.Close()
		tt.Frame()

		// Initially unfocused: KeyDown must start at row 0 ("Zero"), not row 1.
		tt.Press(ui.Point{X: 10, Y: 10}, 0)
		tt.Release(ui.Point{X: 10, Y: 10})
		tt.Frame()
		// Plain click above clicked row 0; clear & unfocus, then verify KeyDown from unfocused selects 0.
		sel.Clear()
		sel.ClearFocus()
		tt.Frame()
		tt.Key(0, ui.KeyDown)
		tt.Frame()
		assertSliceEqual(t, sel.SelectedInOrder(), []int{0})
		if k, ok := sel.Focused(); !ok || k != 0 {
			t.Fatalf("KeyDown from unfocused = (%d, %v), want (0, true)", k, ok)
		}

		// Click "Two" then Shift+Click "One" -> [1, 2].
		if err := tt.Click("Two"); err != nil {
			t.Fatal(err)
		}
		info, ok := tt.AccessNamed("One")
		if !ok {
			t.Fatal("missing One row")
		}
		pt := ui.Point{X: info.Bounds.X + info.Bounds.W/2, Y: info.Bounds.Y + info.Bounds.H/2}
		tt.Press(pt, ui.Shift)
		tt.Release(pt)
		tt.Frame()
		assertSliceEqual(t, sel.SelectedInOrder(), []int{1, 2})

		// RepairClear removing focused row 1 clears focus cleanly.
		items.Set([]rowItem{{ID: 0, Name: "Zero"}, {ID: 2, Name: "Two"}})
		tt.Frame()
		if _, ok := sel.Focused(); ok {
			t.Fatal("expected focus cleared after RepairClear")
		}
		assertNoDiagnostics(t, tt)
	})

	t.Run("empty string key", func(t *testing.T) {
		items := ui.NewSignalFunc([]string{"", "alpha", "beta"}, nil)
		sel := selection.New[string](selection.Options{FocusRepair: selection.RepairClear})
		labelOf := func(s string) string {
			if s == "" {
				return "<empty>"
			}
			return s
		}

		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []string) { sel.Sync(cur) }, nil)
			ui.List(items, func(s string) string { return s }, func(s string, row ui.ListRow) {
				ui.Text(func() string {
					if row.Selected() {
						return "*" + labelOf(s)
					}
					return labelOf(s)
				})
			}).Select(sel.BindFocus("\x00unfocused")).Style(style.Grow(1))
		}, 300, 200)
		defer tt.Close()
		tt.Frame()

		if k, ok := sel.Focused(); ok || k != "" || sel.IsFocused("") || tt.HasExactText("*<empty>") {
			t.Fatalf("empty string key misfocused on initial mount: Focused=(%q,%v) texts=%v", k, ok, tt.Texts())
		}

		if err := tt.Click("<empty>"); err != nil {
			t.Fatal(err)
		}
		if k, ok := sel.Focused(); !ok || k != "" || !sel.IsFocused("") || !tt.HasExactText("*<empty>") {
			t.Fatalf("clicking empty key failed: Focused=(%q,%v) texts=%v", k, ok, tt.Texts())
		}

		sel.ClearFocus()
		tt.Frame()
		if k, ok := sel.Focused(); ok || sel.IsFocused("") || tt.HasExactText("*<empty>") {
			t.Fatalf("ClearFocus on empty key misfocused: Focused=(%q,%v) texts=%v", k, ok, tt.Texts())
		}

		sel.Focus("")
		tt.Frame()
		items.Set([]string{"alpha", "beta"})
		tt.Frame()
		items.Set([]string{"", "alpha", "beta"})
		tt.Frame()
		if _, ok := sel.Focused(); ok || tt.HasExactText("*<empty>") {
			t.Fatalf("empty key misfocused after RepairClear + re-add: texts=%v", tt.Texts())
		}
		assertNoDiagnostics(t, tt)
	})
}

func TestKeyWrapperWithNativeListAndGrid(t *testing.T) {
	t.Run("0-based int keys on ui.List", func(t *testing.T) {
		type rowItem struct {
			ID   int
			Name string
		}
		items := ui.NewSignalFunc([]rowItem{{0, "Zero"}, {1, "One"}}, nil)
		sel := selection.New[selection.Key[int]](selection.Options{FocusRepair: selection.RepairClear})

		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []rowItem) {
				selection.SyncItems(sel, cur, func(it rowItem) selection.Key[int] { return selection.KeyOf(it.ID) }, nil)
			}, nil)
			ui.List(items, func(it rowItem) selection.Key[int] { return selection.KeyOf(it.ID) }, func(it rowItem, row ui.ListRow) {
				ui.Text(func() string {
					if row.Selected() {
						return "*" + it.Name
					}
					return it.Name
				})
			}).Select(sel.FocusSignal()).Style(style.Grow(1))
		}, 300, 200)
		defer tt.Close()
		tt.Frame()

		if _, ok := sel.Focused(); ok || tt.HasExactText("*Zero") {
			t.Fatalf("Key[int] misfocused row 0: texts=%v", tt.Texts())
		}
		if err := tt.Click("Zero"); err != nil {
			t.Fatal(err)
		}
		if k, ok := sel.Focused(); !ok || k != selection.KeyOf(0) || !tt.HasExactText("*Zero") {
			t.Fatalf("clicking KeyOf(0) failed: (%+v, %v) texts=%v", k, ok, tt.Texts())
		}
		sel.ClearFocus()
		tt.Frame()
		if _, ok := sel.Focused(); ok || tt.HasExactText("*Zero") {
			t.Fatalf("ClearFocus on Key[int] misfocused: texts=%v", tt.Texts())
		}
		assertNoDiagnostics(t, tt)
	})

	t.Run("empty string key on ui.GridView", func(t *testing.T) {
		items := ui.NewSignalFunc([]string{"", "alpha"}, nil)
		sel := selection.New[selection.Key[string]](selection.Options{FocusRepair: selection.RepairClear})

		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []string) {
				selection.SyncItems(sel, cur, selection.KeyOf[string], nil)
			}, nil)
			ui.GridView(items, selection.KeyOf[string], func(s string, row ui.ListRow) {
				label := s
				if label == "" {
					label = "<empty>"
				}
				ui.Text(func() string {
					if row.Selected() {
						return "*" + label
					}
					return label
				})
			}).CellSize(100, 48).Select(sel.FocusSignal()).Style(style.Grow(1))
		}, 300, 200)
		defer tt.Close()
		tt.Frame()

		if _, ok := sel.Focused(); ok || tt.HasExactText("*<empty>") {
			t.Fatalf("Key[string] misfocused empty key on GridView: texts=%v", tt.Texts())
		}
		if err := tt.Click("<empty>"); err != nil {
			t.Fatal(err)
		}
		if k, ok := sel.Focused(); !ok || k != selection.KeyOf("") || !tt.HasExactText("*<empty>") {
			t.Fatalf("clicking empty key on GridView failed: (%+v, %v) texts=%v", k, ok, tt.Texts())
		}
		assertNoDiagnostics(t, tt)
	})
}

func TestBindFocusGuards(t *testing.T) {
	assertPanics := func(name string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic", name)
			}
		}()
		fn()
	}

	assertPanics("zero int sentinel", func() {
		selection.New[int]().BindFocus(0)
	})
	assertPanics("zero string sentinel", func() {
		selection.New[string]().BindFocus("")
	})
	assertPanics("conflicting sentinels", func() {
		sel := selection.New[int]()
		sel.BindFocus(-1)
		sel.BindFocus(-2)
	})
	assertPanics("sentinel already in Sync", func() {
		sel := selection.New[int]()
		sel.Sync([]int{-1, 0, 1})
		sel.BindFocus(-1)
	})
	assertPanics("Sync introduces sentinel", func() {
		sel := selection.New[int]()
		sel.BindFocus(-1)
		sel.Sync([]int{0, -1})
	})

	sel := selection.New[int]()
	sel.Sync([]int{0, 1})
	s1 := sel.BindFocus(-1)
	s2 := sel.BindFocus(-1)
	if s1.Peek() != -1 || s2.Peek() != -1 {
		t.Fatalf("initial BindFocus values = (%d, %d), want (-1, -1)", s1.Peek(), s2.Peek())
	}
	sel.Focus(0)
	if s1.Peek() != 0 || s2.Peek() != 0 {
		t.Fatalf("after Focus(0), signals = (%d, %d), want (0, 0)", s1.Peek(), s2.Peek())
	}
	s1.Set(1)
	if k, ok := sel.Focused(); !ok || k != 1 || s2.Peek() != 1 {
		t.Fatalf("after s1.Set(1), Focused=(%d,%v) s2=%d, want (1,true) and 1", k, ok, s2.Peek())
	}
	sel.ClearFocus()
	if s1.Peek() != -1 || s2.Peek() != -1 {
		t.Fatalf("after ClearFocus, signals = (%d, %d), want (-1, -1)", s1.Peek(), s2.Peek())
	}
}

func TestBindFocusLifecycleAndResetReplace(t *testing.T) {
	t.Run("overlapping multi-owner unmount", func(t *testing.T) {
		type rowItem struct {
			ID   int
			Name string
		}
		items := ui.NewSignalFunc([]rowItem{{0, "Zero"}, {1, "One"}, {2, "Two"}}, nil)
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})
		showSidebar := ui.NewSignal(true)

		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []rowItem) {
				selection.SyncItems(sel, cur, func(it rowItem) int { return it.ID }, nil)
			}, nil)
			ui.Row().Style(style.Grow(1)).Children(func() {
				// Owner A: collapsible sidebar that will unmount.
				ui.Show(showSidebar.Get, func() {
					ui.List(items, func(it rowItem) int { return it.ID }, func(it rowItem, row ui.ListRow) {
						ui.Text(func() string {
							if row.Selected() {
								return "*side:" + it.Name
							}
							return "side:" + it.Name
						})
					}).Select(sel.BindFocus(-1)).Style(style.Grow(1))
				})
				// Owner B: surviving main list.
				ui.List(items, func(it rowItem) int { return it.ID }, func(it rowItem, row ui.ListRow) {
					ui.Text(func() string {
						if row.Selected() {
							return "*main:" + it.Name
						}
						return "main:" + it.Name
					})
				}).Select(sel.BindFocus(-1)).Style(style.Grow(1))
			})
		}, 400, 200)
		defer tt.Close()
		tt.Frame()

		// Unmount Owner A while Owner B stays mounted.
		showSidebar.Set(false)
		tt.Frame()

		// Owner B must continue syncing clicks, Focus, and ClearFocus.
		if err := tt.Click("main:Zero"); err != nil {
			t.Fatal(err)
		}
		if k, ok := sel.Focused(); !ok || k != 0 || !tt.HasExactText("*main:Zero") {
			t.Fatalf("after Owner A unmount, click main:Zero Focused=(%d,%v) texts=%v", k, ok, tt.Texts())
		}
		sel.Focus(2)
		tt.Frame()
		if !tt.HasExactText("*main:Two") || tt.HasExactText("*main:Zero") {
			t.Fatalf("after Owner A unmount, Focus(2) failed: texts=%v", tt.Texts())
		}
		sel.ClearFocus()
		tt.Frame()
		if _, ok := sel.Focused(); ok || tt.HasExactText("*main:Zero") || tt.HasExactText("*main:Two") {
			t.Fatalf("after Owner A unmount, ClearFocus failed: texts=%v", tt.Texts())
		}

		// Remount Owner A and verify both stay synced without sentinel conflicts.
		showSidebar.Set(true)
		tt.Frame()
		if err := tt.Click("side:One"); err != nil {
			t.Fatal(err)
		}
		if k, ok := sel.Focused(); !ok || k != 1 || !tt.HasExactText("*side:One") || !tt.HasExactText("*main:One") {
			t.Fatalf("after remounting Owner A, click side:One Focused=(%d,%v) texts=%v", k, ok, tt.Texts())
		}
		assertNoDiagnostics(t, tt)
	})

	t.Run("DynamicOn List to Grid swap preserves focus", func(t *testing.T) {
		type rowItem struct {
			ID   int
			Name string
		}
		items := ui.NewSignalFunc([]rowItem{{0, "Zero"}, {1, "One"}, {2, "Two"}}, nil)
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})
		viewMode := ui.NewSignal("List")

		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []rowItem) {
				selection.SyncItems(sel, cur, func(it rowItem) int { return it.ID }, nil)
			}, nil)
			ui.DynamicOn(viewMode.Get, func(mode string) {
				if mode == "List" {
					ui.List(items, func(it rowItem) int { return it.ID }, func(it rowItem, row ui.ListRow) {
						ui.Text(func() string {
							if row.Selected() {
								return "*" + it.Name
							}
							return it.Name
						})
					}).Select(sel.BindFocus(-1)).Style(style.Grow(1))
					return
				}
				ui.GridView(items, func(it rowItem) int { return it.ID }, func(it rowItem, row ui.ListRow) {
					ui.Text(func() string {
						if row.Selected() {
							return "*" + it.Name
						}
						return it.Name
					})
				}).CellSize(100, 48).Select(sel.BindFocus(-1)).Style(style.Grow(1))
			})
		}, 400, 200)
		defer tt.Close()
		tt.Frame()

		if err := tt.Click("Zero"); err != nil {
			t.Fatal(err)
		}
		if !sel.IsFocused(0) || !tt.HasExactText("*Zero") {
			t.Fatalf("List click Zero failed: texts=%v", tt.Texts())
		}

		// Swap List -> GridView: focus on 0 is preserved and GridView clicks still update sel.
		viewMode.Set("Grid")
		tt.Frame()
		if k, ok := sel.Focused(); !ok || k != 0 || !tt.HasExactText("*Zero") {
			t.Fatalf("after swap to Grid, Focused=(%d,%v) texts=%v", k, ok, tt.Texts())
		}
		if err := tt.Click("Two"); err != nil {
			t.Fatal(err)
		}
		if k, ok := sel.Focused(); !ok || k != 2 || !tt.HasExactText("*Two") {
			t.Fatalf("Grid click Two failed: Focused=(%d,%v) texts=%v", k, ok, tt.Texts())
		}

		// Swap GridView -> List and ClearFocus -> row 0 is not misfocused.
		viewMode.Set("List")
		tt.Frame()
		if !tt.HasExactText("*Two") {
			t.Fatalf("after swap back to List, texts=%v", tt.Texts())
		}
		sel.ClearFocus()
		tt.Frame()
		if _, ok := sel.Focused(); ok || tt.HasExactText("*Zero") || tt.HasExactText("*Two") {
			t.Fatalf("after swap + ClearFocus, misfocused: texts=%v", tt.Texts())
		}
		assertNoDiagnostics(t, tt)
	})

	t.Run("Reset and Replace with active BindFocus", func(t *testing.T) {
		items := ui.NewSignalFunc([]int{0, 1, 2}, nil)
		sel := selection.New[int](selection.Options{FocusRepair: selection.RepairClear})

		tt := ui.NewTester(func() {
			ui.WatchFunc(items.Get, func(cur, _ []int) { sel.Sync(cur) }, nil)
			ui.List(items, func(id int) int { return id }, func(id int, row ui.ListRow) {
				label := string(rune('A' + id))
				ui.Text(func() string {
					if row.Selected() {
						return "*" + label
					}
					return label
				})
			}).Select(sel.BindFocus(-1)).Style(style.Grow(1))
		}, 300, 200)
		defer tt.Close()
		tt.Frame()

		if err := tt.Click("A"); err != nil {
			t.Fatal(err)
		}
		if !sel.IsFocused(0) || !tt.HasExactText("*A") {
			t.Fatalf("click A failed: texts=%v", tt.Texts())
		}

		// Replace updates selection without touching focus.
		sel.Replace(1, 2)
		tt.Frame()
		if k, ok := sel.Focused(); !ok || k != 0 || !tt.HasExactText("*A") {
			t.Fatalf("Replace disturbed focus: Focused=(%d,%v) texts=%v", k, ok, tt.Texts())
		}
		assertSliceEqual(t, sel.SelectedInOrder(), []int{1, 2})

		// Reset clears focus and selection; row 0 ("A") must not be misfocused.
		sel.Reset([]int{0, 1, 2})
		tt.Frame()
		if _, ok := sel.Focused(); ok || sel.Count() != 0 || tt.HasExactText("*A") {
			t.Fatalf("Reset left focus/selection or misfocused row 0: count=%d texts=%v", sel.Count(), tt.Texts())
		}
		assertNoDiagnostics(t, tt)
	})
}

func assertSliceEqual[T comparable](t *testing.T, got, want []T) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func assertNoDiagnostics(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if u := tt.Untracked(); len(u) > 0 {
		t.Fatalf("unexpected Untracked reads: %v", u)
	}
	if w := tt.OwnedWrites(); len(w) > 0 {
		t.Fatalf("unexpected OwnedWrites: %v", w)
	}
	if s := tt.StaticEffects(); len(s) > 0 {
		t.Fatalf("unexpected StaticEffects: %v", s)
	}
}
