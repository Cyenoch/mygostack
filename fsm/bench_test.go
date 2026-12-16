package fsm_test

import (
	"testing"

	"github.com/Cyenoch/mygostack/fsm"
)

func BenchmarkCanUnguarded(b *testing.B) {
	builder := fsm.New[testState, testEvent](stIdle)
	builder.State(stIdle).On(evStart, stLoading)
	builder.State(stLoading)
	def := builder.MustBuild()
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
	builder := fsm.New[testState, testEvent](stIdle)
	builder.State(stIdle).On(evStart, stLoading).Guard(func() bool { return ready })
	builder.State(stLoading)
	def := builder.MustBuild()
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
	builder := fsm.New[testState, testEvent](stIdle)
	builder.State(stIdle).
		OnInternal(evPing).Action(func(_ fsm.Transition[testState, testEvent]) {
		hits++
	})
	def := builder.MustBuild()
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
	builder := fsm.New[testState, testEvent](stIdle)
	builder.State(stIdle).On(evStart, stLoading)
	builder.State(stLoading).On(evReset, stIdle)
	def := builder.MustBuild()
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
