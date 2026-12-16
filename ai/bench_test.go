package ai_test

import (
	"context"
	"iter"
	"testing"

	"github.com/Cyenoch/mygostack/ai"
	"github.com/egoist/mygo/ui"
)

func BenchmarkIngestDeltaWarm(b *testing.B) {
	acc := ai.NewAccumulator()
	ev := ai.TextDelta("tok ")
	for range 512 {
		acc.Ingest(ev)
	}
	acc.Reset()

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		acc.Ingest(ev)
		if i&255 == 255 {
			acc.Reset()
		}
	}
}

func BenchmarkStream1kTokensHeadless(b *testing.B) {
	ev := ai.TextDelta("word")
	finish := ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 16, OutputTokens: 1000, TotalTokens: 1016})
	transport := ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			for range 1000 {
				if !yield(ev, nil) {
					return
				}
			}
			yield(finish, nil)
		}
	})

	sess := ai.NewSession(transport)
	defer sess.Close()

	// Warm internal scratch buffers once, matching real multi-turn chat sessions.
	if err := sess.Send("go"); err != nil {
		b.Fatal(err)
	}
	if err := sess.Wait(context.Background()); err != nil {
		b.Fatal(err)
	}
	sess.Clear()

	ctx := context.Background()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := sess.Send("go"); err != nil {
			b.Fatal(err)
		}
		if err := sess.Wait(ctx); err != nil {
			b.Fatal(err)
		}
		sess.Clear()
	}
}

func BenchmarkUIFlushBurst50Chunks(b *testing.B) {
	burstReq := make(chan struct{})
	burstDone := make(chan struct{})
	ev := ai.TextDelta("tok ")

	transport := ai.TransportFunc(func(ctx context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			if !yield(ev, nil) {
				return
			}
			for {
				select {
				case <-ctx.Done():
					return
				case <-burstReq:
					for range 50 {
						if !yield(ev, nil) {
							return
						}
					}
					burstDone <- struct{}{}
				}
			}
		}
	})

	var chat *ai.ChatView
	var observed string
	tt := ui.NewTester(func() {
		chat = ai.UseChat(transport, ai.SessionOptions{ThreadID: "bench"})
		ui.Watch(chat.StreamingText().Get, func(val, _ string) {
			observed = val
		})
	}, 400, 200)
	defer tt.Close()

	if err := chat.Send("start"); err != nil {
		b.Fatal(err)
	}
	for observed == "" {
		tt.Frame()
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := range b.N {
		burstReq <- struct{}{}
		<-burstDone
		tt.Frame()
		// Periodically restart stream so accumulated text stays ~4 KiB rather than growing unboundedly with b.N.
		if i&15 == 15 {
			b.StopTimer()
			observed = ""
			chat.Clear()
			tt.Frame()
			if err := chat.Send("start"); err != nil {
				b.Fatal(err)
			}
			for observed == "" {
				tt.Frame()
			}
			b.StartTimer()
		}
	}
}

func BenchmarkStatusAndSlotHotRead(b *testing.B) {
	hold := make(chan struct{})
	defer close(hold)

	transport := ai.TransportFunc(func(ctx context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			if !yield(ai.TextDelta("hot-slot"), nil) {
				return
			}
			select {
			case <-ctx.Done():
			case <-hold:
			}
		}
	})

	var chat *ai.ChatView
	tt := ui.NewTester(func() {
		chat = ai.UseChat(transport, ai.SessionOptions{ThreadID: "hot"})
		ui.Text(chat.StreamingText().Get)
	}, 300, 120)
	defer tt.Close()

	if err := chat.Send("go"); err != nil {
		b.Fatal(err)
	}
	for chat.StreamingText().Peek() == "" {
		tt.Frame()
	}
	slotReader := chat.SlotText(0)

	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if chat.PeekStatus().Phase != ai.PhaseStreaming {
			b.Fatal("expected PhaseStreaming")
		}
		if slotReader.Peek() != "hot-slot" {
			b.Fatal("unexpected slot text")
		}
	}
}
