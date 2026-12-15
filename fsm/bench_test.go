package fsm_test

import (
	"testing"

	"github.com/Cyenoch/mygostack/fsm"
)

func BenchmarkCanUnguarded(b *testing.B) {
	def := fsm.New[testState, testEvent](stIdle).
		State(stIdle, fsm.On(evStart, stLoading)).
		State(stLoading).
		MustBuild()
	m := fsm.Start(def)
	defer m.Stop()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !m.Can(evStart) {
			b.Fatal("expected true")
		}
	}
}

func BenchmarkCanGuarded(b *testing.B) {
	ready := true
	def := fsm.New[testState, testEvent](stIdle).
		State(stIdle, fsm.On(evStart, stLoading).Guard(func() bool { return ready })).
		State(stLoading).
		MustBuild()
	m := fsm.Start(def)
	defer m.Stop()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !m.Can(evStart) {
			b.Fatal("expected true")
		}
	}
}

func BenchmarkSendOnInternal(b *testing.B) {
	hits := 0
	def := fsm.New[testState, testEvent](stIdle).
		State(stIdle, fsm.OnInternal[testState](evPing).Action(func(_ fsm.Transition[testState, testEvent]) {
			hits++
		})).
		MustBuild()
	m := fsm.Start(def)
	defer m.Stop()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := m.Send(evPing); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSendNormalTransition(b *testing.B) {
	def := fsm.New[testState, testEvent](stIdle).
		State(stIdle, fsm.On(evStart, stLoading)).
		State(stLoading, fsm.On(evReset, stIdle)).
		MustBuild()
	m := fsm.Start(def)
	defer m.Stop()

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := m.Send(evStart); err != nil {
			b.Fatal(err)
		}
		if err := m.Send(evReset); err != nil {
			b.Fatal(err)
		}
	}
}
