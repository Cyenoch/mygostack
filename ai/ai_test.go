package ai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/Cyenoch/mygostack/ai"
	"github.com/egoist/mygo/ui"
)

func assertCleanTester(t *testing.T, tt *ui.Tester) {
	t.Helper()
	if got := tt.Untracked(); len(got) != 0 {
		t.Fatalf("Tester.Untracked() = %v, want empty", got)
	}
	if got := tt.OwnedWrites(); len(got) != 0 {
		t.Fatalf("Tester.OwnedWrites() = %v, want empty", got)
	}
	if got := tt.StaticEffects(); len(got) != 0 {
		t.Fatalf("Tester.StaticEffects() = %v, want empty", got)
	}
}

func TestReadSSEFramingLargePayloadsAndTruncation(t *testing.T) {
	largeBody := strings.Repeat("x", 160*1024) // >64 KiB bufio.Scanner default limit
	rawSSE := strings.Join([]string{
		": proxy keepalive comment",
		"event: custom",
		"id: evt-1",
		"retry: 250",
		"data: line1",
		"data: line2",
		"",
		"id: evt-large",
		"data: " + largeBody,
		"",
		"data: [DONE]",
		"data: ignored-after-done",
		"",
	}, "\r\n")

	type captured struct {
		event string
		id    string
		retry time.Duration
		data  string
	}
	var got []captured
	for frame, err := range ai.ReadSSE(context.Background(), strings.NewReader(rawSSE)) {
		if err != nil {
			t.Fatalf("unexpected ReadSSE error: %v", err)
		}
		got = append(got, captured{
			event: frame.Event,
			id:    frame.ID,
			retry: frame.Retry,
			data:  string(frame.Data),
		})
	}
	if len(got) != 2 {
		t.Fatalf("len(got) = %d, want 2", len(got))
	}
	if got[0].event != "custom" || got[0].id != "evt-1" || got[0].retry != 250*time.Millisecond || got[0].data != "line1\nline2" {
		t.Fatalf("unexpected frame[0]: %+v", got[0])
	}
	if got[1].id != "evt-large" || len(got[1].data) != len(largeBody) {
		t.Fatalf("unexpected frame[1] id=%q len=%d", got[1].id, len(got[1].data))
	}

	// Undispatched SSE data at EOF without blank line must yield ErrStreamTruncated.
	var truncErr error
	for _, err := range ai.ReadSSE(context.Background(), strings.NewReader("data: {\"kind\":\"text_delta\",\"delta\":\"cut\"}\n")) {
		if err != nil {
			truncErr = err
		}
	}
	if !errors.Is(truncErr, ai.ErrStreamTruncated) {
		t.Fatalf("expected ErrStreamTruncated on undispatched SSE EOF, got %v", truncErr)
	}

	// Mid-line EOF without newline must yield ErrStreamTruncated.
	truncErr = nil
	for _, err := range ai.ReadSSE(context.Background(), strings.NewReader("data: {\"kind\":\"text_delta\"")) {
		if err != nil {
			truncErr = err
		}
	}
	if !errors.Is(truncErr, ai.ErrStreamTruncated) {
		t.Fatalf("expected ErrStreamTruncated on mid-line SSE EOF, got %v", truncErr)
	}

	// Canceled context on mid-line EOF reports context.Canceled rather than truncation.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var cancelErr error
	for _, err := range ai.ReadSSE(ctx, strings.NewReader("data: partial")) {
		if err != nil {
			cancelErr = err
		}
	}
	if !errors.Is(cancelErr, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", cancelErr)
	}
}

func TestReadNDJSONLargePayloadsAndTruncation(t *testing.T) {
	largeJSON := `{"payload":"` + strings.Repeat("y", 140*1024) + `"}`
	stream := "\n  \n" + `{"a":1}` + "\r\n" + largeJSON + "\n"

	var records []string
	for rec, err := range ai.ReadNDJSON(context.Background(), strings.NewReader(stream)) {
		if err != nil {
			t.Fatalf("unexpected ReadNDJSON error: %v", err)
		}
		records = append(records, string(rec))
	}
	if len(records) != 2 || records[0] != `{"a":1}` || records[1] != largeJSON {
		t.Fatalf("unexpected NDJSON records count=%d", len(records))
	}

	var truncErr error
	for _, err := range ai.ReadNDJSON(context.Background(), strings.NewReader(`{"a":1}`+"\n"+`{"cut":tr`)) {
		if err != nil {
			truncErr = err
		}
	}
	if !errors.Is(truncErr, ai.ErrStreamTruncated) {
		t.Fatalf("expected ErrStreamTruncated, got %v", truncErr)
	}
}

func TestDecodeSSEEventsEndToEndWithSession(t *testing.T) {
	sseWire := strings.Join([]string{
		`id: cur-1`,
		`data: {"kind":"reasoning_delta","delta":"Checking indices..."}`,
		``,
		`id: cur-2`,
		`data: {"kind":"text_delta","delta":"Latency is "}`,
		``,
		`id: cur-3`,
		`data: {"kind":"text_delta","delta":"34ms."}`,
		``,
		`id: cur-4`,
		`data: {"kind":"run_finish","finish":"stop","usage":{"input_tokens":12,"output_tokens":6,"total_tokens":18}}`,
		``,
		`data: [DONE]`,
		``,
	}, "\n")

	transport := ai.TransportFunc(func(ctx context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return ai.DecodeSSEEvents(ai.ReadSSE(ctx, strings.NewReader(sseWire)))
	})

	sess := ai.NewSession(transport, ai.SessionOptions{ThreadID: "th-sse", Model: "hydrogen-4"})
	defer sess.Close()

	if err := sess.Send("Check p95"); err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if err := sess.Wait(context.Background()); err != nil {
		t.Fatalf("Wait failed: %v", err)
	}

	if st := sess.Status(); st.Phase != ai.PhaseIdle {
		t.Fatalf("Status = %+v, want PhaseIdle", st)
	}
	msgs := sess.Committed()
	if len(msgs) != 2 {
		t.Fatalf("len(Committed) = %d, want 2", len(msgs))
	}
	reply := msgs[1]
	if reply.Reasoning() != "Checking indices..." || reply.Text() != "Latency is 34ms." {
		t.Fatalf("unexpected reply text=%q reasoning=%q", reply.Text(), reply.Reasoning())
	}
	if sess.Usage().TotalTokens != 18 {
		t.Fatalf("Usage = %+v, want 18 total tokens", sess.Usage())
	}
}

func TestEmptyStreamCreatesNoGhostAssistantMessage(t *testing.T) {
	transport := ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			if !yield(ai.RunStart("r1", "m1"), nil) {
				return
			}
			yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
		}
	})
	sess := ai.NewSession(transport)
	defer sess.Close()

	if err := sess.Send("ping"); err != nil {
		t.Fatal(err)
	}
	if err := sess.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	msgs := sess.Committed()
	if len(msgs) != 1 || msgs[0].Role != ai.RoleUser {
		t.Fatalf("expected only user message without ghost assistant bubble, got %+v", msgs)
	}
}

func TestParallelToolsMultiSegmentInterleavingAndMissingDoneSafetyNet(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var nowUnix atomic.Int64
		nowUnix.Store(1_700_000_000)
		clk := ai.ClockFunc(func() time.Time {
			return time.Unix(nowUnix.Load(), 0)
		})

		type weatherIn struct {
			City string `json:"city"`
		}
		type weatherOut struct {
			TempF int `json:"temp_f"`
		}

		bothEntered := make(chan struct{}, 2)
		releaseTools := make(chan struct{})

		weatherTool := ai.DefineTool(ai.ToolSpec[weatherIn, weatherOut]{
			Name:        "get_weather",
			Description: "Fetch temperature",
			Execute: func(_ context.Context, in weatherIn) (weatherOut, error) {
				bothEntered <- struct{}{}
				<-releaseTools
				if in.City == "NYC" {
					return weatherOut{TempF: 72}, nil
				}
				return weatherOut{TempF: 61}, nil
			},
		})

		var seenStep2Parts []ai.Part
		transport := ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				if req.Step == 1 {
					_ = yield(ai.ReasoningDelta("Need NYC and SFO weather."), nil) &&
						yield(ai.ReasoningDone("sig-opaque-1", false), nil) &&
						yield(ai.TextStart("a-1"), nil) &&
						yield(ai.TextDelta("Checking both cities..."), nil) &&
						// Interleaved parallel tool call deltas; call_2 omits ToolCallDone to test safety net!
						yield(ai.ToolCallStart("call_1", "get_weather"), nil) &&
						yield(ai.ToolCallStart("call_2", "get_weather"), nil) &&
						yield(ai.ToolCallDelta("call_1", `{"city":`), nil) &&
						yield(ai.ToolCallDelta("call_2", `{"city":"SFO"}`), nil) &&
						yield(ai.ToolCallDelta("call_1", `"WRONG"}`), nil) &&
						// Authoritative Raw override on ToolCallDone for call_1:
						yield(ai.ToolCallDone("call_1", json.RawMessage(`{"city":"NYC"}`)), nil) &&
						// Duplicate ToolCallStart and unknown call_99 delta must be safely ignored:
						yield(ai.ToolCallStart("call_1", "get_weather"), nil) &&
						yield(ai.ToolCallDelta("call_99", `{"ignored":true}`), nil) &&
						yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{InputTokens: 10, OutputTokens: 15, TotalTokens: 25}), nil)
					return
				}
				// Step 2: verify history contains assistant in-progress turn with tool calls + results in arrival order.
				lastMsg := req.Messages[len(req.Messages)-1]
				seenStep2Parts = slices.Clone(lastMsg.Parts)
				_ = yield(ai.TextStart("a-1"), nil) &&
					yield(ai.TextDelta("NYC is 72F and SFO is 61F."), nil) &&
					yield(ai.SourceEvent("src-1", "NOAA", "https://weather.gov", "Station report"), nil) &&
					yield(ai.AttachmentEvent("chart.png", "image/png", "", []byte{0x89, 0x50}), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 30, OutputTokens: 12, TotalTokens: 42}), nil)
			}
		})

		sess := ai.NewSession(transport, ai.SessionOptions{
			Tools: []ai.Tool{weatherTool},
			Clock: clk,
		})
		defer sess.Close()

		if err := sess.Send("Compare NYC and SFO"); err != nil {
			t.Fatal(err)
		}

		// Both tools MUST enter concurrently before either finishes (proves true parallel execution).
		<-bothEntered
		<-bothEntered
		nowUnix.Add(2) // 2s virtual tool latency
		close(releaseTools)

		if err := sess.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}

		if len(seenStep2Parts) != 6 {
			t.Fatalf("step 2 saw %d parts, want 6: %+v", len(seenStep2Parts), seenStep2Parts)
		}

		msgs := sess.Committed()
		if len(msgs) != 2 {
			t.Fatalf("len(Committed) = %d, want 2", len(msgs))
		}
		parts := msgs[1].Parts
		// Expected order: Reasoning, Text(seg1), ToolCall(call_1), ToolCall(call_2),
		// ToolResult(call_1), ToolResult(call_2), Text(seg2), Source, Attachment.
		wantKinds := []ai.PartKind{
			ai.PartReasoning,
			ai.PartText,
			ai.PartToolCall,
			ai.PartToolCall,
			ai.PartToolResult,
			ai.PartToolResult,
			ai.PartText,
			ai.PartSource,
			ai.PartAttachment,
		}
		if len(parts) != len(wantKinds) {
			t.Fatalf("len(parts) = %d, want %d: %+v", len(parts), len(wantKinds), parts)
		}
		for i, wk := range wantKinds {
			if parts[i].Kind != wk {
				t.Fatalf("parts[%d].Kind = %v, want %v", i, parts[i].Kind, wk)
			}
		}
		if parts[0].Signature != "sig-opaque-1" {
			t.Fatalf("reasoning signature lost: %+v", parts[0])
		}
		if parts[1].Text != "Checking both cities..." || parts[6].Text != "NYC is 72F and SFO is 61F." {
			t.Fatalf("multi-segment text corrupted: seg1=%q seg2=%q", parts[1].Text, parts[6].Text)
		}
		if parts[2].ID != "call_1" || !bytes.Equal(parts[2].Args, []byte(`{"city":"NYC"}`)) || parts[2].Duration != 2*time.Second {
			t.Fatalf("unexpected call_1 part: %+v", parts[2])
		}
		if parts[3].ID != "call_2" || parts[3].ToolState != ai.ToolSucceeded {
			t.Fatalf("unexpected call_2 part: %+v", parts[3])
		}
		if sess.Usage().TotalTokens != 67 {
			t.Fatalf("cumulative usage = %+v, want 67", sess.Usage())
		}
	})
}

func TestHumanApprovalEditArgsDenyBatchAndSnapshotHydrateResume(t *testing.T) {
	type patchIn struct {
		File        string `json:"file"`
		Destructive bool   `json:"destructive"`
	}
	type patchOut struct {
		Applied string `json:"applied"`
	}

	var executedFiles []string
	patchTool := ai.DefineTool(ai.ToolSpec[patchIn, patchOut]{
		Name: "apply_patch",
		NeedsApproval: func(in patchIn) bool {
			return in.Destructive
		},
		Execute: func(_ context.Context, in patchIn) (patchOut, error) {
			executedFiles = append(executedFiles, in.File)
			return patchOut{Applied: in.File}, nil
		},
	})

	makeTransport := func(serverDecisionsOut *[]ai.ApprovalDecision) ai.Transport {
		return ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				if req.Step == 1 && len(req.Messages) == 1 {
					_ = yield(ai.TextDelta("Proposed two patches and one remote deploy."), nil) &&
						yield(ai.ToolCallStart("c1", "apply_patch"), nil) &&
						yield(ai.ToolCallDone("c1", json.RawMessage(`{"file":"prod.yaml","destructive":true}`)), nil) &&
						yield(ai.ToolCallStart("c2", "apply_patch"), nil) &&
						yield(ai.ToolCallDone("c2", json.RawMessage(`{"file":"secrets.env","destructive":true}`)), nil) &&
						// Unregistered server-owned tool paused via FinishInterrupt:
						yield(ai.ToolCallStart("c3", "remote_deploy"), nil) &&
						yield(ai.ToolCallDone("c3", json.RawMessage(`{"region":"eu"}`)), nil) &&
						yield(ai.RunFinish(ai.FinishInterrupt, ai.Usage{TotalTokens: 20}), nil)
					return
				}
				if serverDecisionsOut != nil && len(req.Approvals) > 0 {
					*serverDecisionsOut = slices.Clone(req.Approvals)
				}
				// Verify denied c2 still emitted a synthetic PartToolResult preserving tool pairing!
				last := req.Messages[len(req.Messages)-1]
				hasDeniedResult := false
				for _, p := range last.Parts {
					if p.Kind == ai.PartToolResult && p.ID == "c2" && p.Outcome == ai.OutcomeDenied {
						hasDeniedResult = true
					}
				}
				if !hasDeniedResult {
					yield(ai.Event{}, errors.New("missing synthetic denied PartToolResult for c2"))
					return
				}
				_ = yield(ai.TextDelta("Applied staging.yaml, skipped secrets.env."), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{TotalTokens: 10}), nil)
			}
		})
	}

	var decisions []ai.ApprovalDecision
	sess1 := ai.NewSession(makeTransport(&decisions), ai.SessionOptions{
		ThreadID: "th-approve",
		Tools:    []ai.Tool{patchTool},
	})
	defer sess1.Close()

	if err := sess1.Send("Deploy changes"); err != nil {
		t.Fatal(err)
	}
	if err := sess1.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}

	if st := sess1.Status(); st.Phase != ai.PhaseAwaitingApproval {
		t.Fatalf("Status = %+v, want PhaseAwaitingApproval", st)
	}
	if err := sess1.Send("normal send blocked"); !errors.Is(err, ai.ErrAwaitingApproval) {
		t.Fatalf("expected ErrAwaitingApproval, got %v", err)
	}
	if len(sess1.PendingApprovals()) != 3 {
		t.Fatalf("PendingApprovals = %d, want 3", len(sess1.PendingApprovals()))
	}

	// Capture JSON-roundtripped Snapshot while paused, hydrate into a brand-new Session, and finish approval there!
	rawSnap, err := json.Marshal(sess1.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var restoredSnap ai.Snapshot
	if err := json.Unmarshal(rawSnap, &restoredSnap); err != nil {
		t.Fatal(err)
	}
	if !restoredSnap.Equal(sess1.Snapshot()) {
		t.Fatalf("Snapshot JSON roundtrip broke Snapshot.Equal")
	}

	sess2 := ai.NewSession(makeTransport(&decisions), ai.SessionOptions{
		Tools: []ai.Tool{patchTool},
	})
	defer sess2.Close()
	if !sess2.Hydrate(restoredSnap) {
		t.Fatal("expected Hydrate on fresh session to succeed")
	}
	if sess2.Status().Phase != ai.PhaseAwaitingApproval || len(sess2.PendingApprovals()) != 3 {
		t.Fatalf("restored session did not preserve PhaseAwaitingApproval: %+v", sess2.Status())
	}

	// 1. Approve c1 with edited JSON args (prod.yaml -> staging.yaml)
	if err := sess2.ApproveToolWithArgs("c1", json.RawMessage(`{"file":"staging.yaml","destructive":true}`)); err != nil {
		t.Fatal(err)
	}
	// Still 2 pending approvals: must stay in PhaseAwaitingApproval.
	if sess2.Status().Phase != ai.PhaseAwaitingApproval {
		t.Fatalf("expected PhaseAwaitingApproval until batch complete, got %v", sess2.Status().Phase)
	}
	// 2. Deny c2
	if err := sess2.DenyTool("c2", "never touch secrets"); err != nil {
		t.Fatal(err)
	}
	// 3. Approve server-owned c3 -> triggers execution & continuation!
	if err := sess2.ApproveTool("c3"); err != nil {
		t.Fatal(err)
	}
	if err := sess2.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}

	if sess2.Status().Phase != ai.PhaseIdle {
		t.Fatalf("Status after approval resume = %+v, want PhaseIdle", sess2.Status())
	}
	if !slices.Equal(executedFiles, []string{"staging.yaml"}) {
		t.Fatalf("executedFiles = %v, want [staging.yaml]", executedFiles)
	}
	if len(decisions) != 1 || decisions[0].CallID != "c3" || !decisions[0].Approved {
		t.Fatalf("server approval decision not forwarded: %+v", decisions)
	}
}

func TestStopClearFencingEditReloadMaxStepsAndFatalToolError(t *testing.T) {
	// 1. Mid-stream Stop preserves partial prose; Clear fences stale chunks.
	blockCh := make(chan struct{})
	chunkEmitted := make(chan struct{}, 2)
	transport := ai.TransportFunc(func(ctx context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			if !yield(ai.TextDelta("Partial prose before stop"), nil) {
				return
			}
			chunkEmitted <- struct{}{}
			<-blockCh
			// Even if a buggy transport ignores ctx.Done() and yields late chunks, Session must drop them!
			_ = yield(ai.TextDelta(" STALE_LEAK"), nil)
			_ = ctx
		}
	})

	sess := ai.NewSession(transport)
	defer sess.Close()

	if err := sess.Send("Start"); err != nil {
		t.Fatal(err)
	}
	<-chunkEmitted
	sess.Stop()

	if st := sess.Status(); st.Phase != ai.PhaseStopped || st.Kind != ai.ErrorCanceled {
		t.Fatalf("expected PhaseStopped/ErrorCanceled, got %+v", st)
	}
	msgs := sess.Committed()
	if len(msgs) != 2 || msgs[1].Text() != "Partial prose before stop" || msgs[1].StopReason != ai.StopAborted {
		t.Fatalf("Stop did not commit partial assistant message cleanly: %+v", msgs)
	}

	// Start another stream and Clear() mid-flight, then unblock old goroutines.
	if err := sess.Send("Second"); err != nil {
		t.Fatal(err)
	}
	<-chunkEmitted
	sess.Clear()
	close(blockCh)
	time.Sleep(10 * time.Millisecond)

	if len(sess.Committed()) != 0 || sess.Status().Phase != ai.PhaseIdle {
		t.Fatalf("stale chunk leaked after Clear: committed=%+v status=%+v", sess.Committed(), sess.Status())
	}

	// 2. EditText & Reload & PrepareMessages compaction.
	var callNum atomic.Int32
	var preparedLens []int
	branchTransport := ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		n := callNum.Add(1)
		preparedLens = append(preparedLens, len(req.Messages))
		return func(yield func(ai.Event, error) bool) {
			_ = yield(ai.TextDelta(fmt.Sprintf("reply-%d:%s", n, req.Messages[len(req.Messages)-1].Text())), nil) &&
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{TotalTokens: 5}), nil)
		}
	})

	branchSess := ai.NewSession(branchTransport, ai.SessionOptions{
		PrepareMessages: func(history []ai.Message) []ai.Message {
			if len(history) > 2 {
				return history[len(history)-2:]
			}
			return history
		},
	})
	defer branchSess.Close()

	_ = branchSess.Send("q1")
	_ = branchSess.Wait(context.Background())
	_ = branchSess.Send("q2")
	_ = branchSess.Wait(context.Background())

	if err := branchSess.Reload(); err != nil {
		t.Fatal(err)
	}
	_ = branchSess.Wait(context.Background())
	committed := branchSess.Committed()
	if len(committed) != 4 || committed[3].Text() != "reply-3:q2" {
		t.Fatalf("unexpected Reload transcript: %+v", committed)
	}

	firstUserID := committed[0].ID
	if err := branchSess.EditText(firstUserID, "q1-edited"); err != nil {
		t.Fatal(err)
	}
	_ = branchSess.Wait(context.Background())
	committed = branchSess.Committed()
	if len(committed) != 2 || committed[0].Rev != 2 || committed[1].Text() != "reply-4:q1-edited" {
		t.Fatalf("unexpected EditText transcript: %+v", committed)
	}
	if !slices.Contains(preparedLens, 2) {
		t.Fatalf("expected PrepareMessages compaction to run, lens=%v", preparedLens)
	}

	// 3. MaxSteps ceiling & FatalToolError.
	loopTool := ai.DefineTool(ai.ToolSpec[struct{}, string]{
		Name: "loop_tool",
		Execute: func(_ context.Context, _ struct{}) (string, error) {
			return "again", nil
		},
	})
	loopSess := ai.NewSession(ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			_ = yield(ai.ToolCallStart("c", "loop_tool"), nil) &&
				yield(ai.ToolCallDone("c", nil), nil) &&
				yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{}), nil)
		}
	}), ai.SessionOptions{Tools: []ai.Tool{loopTool}, MaxSteps: 2})
	defer loopSess.Close()

	_ = loopSess.Send("infinite")
	_ = loopSess.Wait(context.Background())
	if loopSess.Status().Phase != ai.PhaseFailed || loopSess.Status().Kind != ai.ErrorMaxSteps || !errors.Is(loopSess.Err(), ai.ErrMaxStepsExceeded) {
		t.Fatalf("expected ErrorMaxSteps, got status=%+v err=%v", loopSess.Status(), loopSess.Err())
	}

	fatalTool := ai.DefineTool(ai.ToolSpec[struct{}, string]{
		Name: "fatal_tool",
		Execute: func(_ context.Context, _ struct{}) (string, error) {
			return "", ai.FatalToolError(errors.New("disk corrupted"))
		},
	})
	fatalSess := ai.NewSession(ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			_ = yield(ai.ToolCallStart("f1", "fatal_tool"), nil) &&
				yield(ai.ToolCallDone("f1", nil), nil) &&
				yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{}), nil)
		}
	}), ai.SessionOptions{Tools: []ai.Tool{fatalTool}})
	defer fatalSess.Close()

	_ = fatalSess.Send("boom")
	_ = fatalSess.Wait(context.Background())
	if fatalSess.Status().Phase != ai.PhaseFailed || fatalSess.Status().Kind != ai.ErrorTool {
		t.Fatalf("expected PhaseFailed/ErrorTool, got %+v", fatalSess.Status())
	}
}

func TestUseChatTwoLaneZeroRemakesStateSignalAndStructuredOutput(t *testing.T) {
	type diagnosis struct {
		Service string `json:"service"`
		P95MS   int    `json:"p95_ms"`
	}

	tokenGate := make(chan string, 16)
	finishGate := make(chan struct{})
	streamStarted := make(chan struct{}, 2)

	transport := ai.TransportFunc(func(ctx context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			streamStarted <- struct{}{}
			if !yield(ai.ReasoningDelta("Inspecting traces"), nil) {
				return
			}
			for tok := range tokenGate {
				if !yield(ai.TextDelta(tok), nil) {
					return
				}
			}
			select {
			case <-ctx.Done():
				return
			case <-finishGate:
				_ = yield(ai.DataEvent("application/json", json.RawMessage(`{"service":"api-prod","p95_ms":34}`)), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 20, OutputTokens: 30, TotalTokens: 50}), nil)
			}
		}
	})

	persistSig := ui.NewSignalFunc(ai.Snapshot{
		Schema:   1,
		Revision: 1,
		ThreadID: "th-ui",
		Messages: []ai.Message{
			{ID: "seed-1", Rev: 1, Role: ai.RoleUser, Parts: []ai.Part{ai.TextPart("Seed question")}},
			{ID: "seed-2", Rev: 1, Role: ai.RoleAssistant, Parts: []ai.Part{ai.TextPart("Seed answer")}},
		},
	}, ai.Snapshot.Equal)

	show := ui.NewSignal(true)
	var chat *ai.ChatView
	var structured ui.Reader[ai.StructuredResult[diagnosis]]

	tt := ui.NewTester(func() {
		ui.Show(show, func() {
			chat = ai.UseChat(transport, ai.SessionOptions{
				ThreadID: "th-ui",
				Model:    "hydrogen-4",
			}, ai.WithStateSignal(persistSig))
			structured = ai.UseStructured[diagnosis](chat)

			ui.Text(func() string { return "phase:" + chat.Status().Phase.String() })
			ui.Text(func() string { return "stream:" + chat.StreamingText().Get() })
			ui.Text(func() string { return "reason:" + chat.StreamingReasoning().Get() })
			ui.Text(func() string {
				sr := structured.Get()
				return fmt.Sprintf("struct:%s:%s:%d", sr.Phase, sr.Value.Service, sr.Value.P95MS)
			})

			ui.For(chat.CommittedRefs().Get, ai.MessageRef.Key, func(ref ai.MessageRef) {
				msg, _ := chat.Message(ref.ID)
				ui.Text("committed:" + msg.Text())
			})
			ui.Show(chat.HasActive, func() {
				ui.For(chat.ActiveSlots().Get, ai.PartSlot.Key, func(slot ai.PartSlot) {
					ui.Text(func() string {
						return fmt.Sprintf("slot-%d:%s", slot.Index, chat.SlotText(slot.Index).Get())
					})
				})
			})
		})
	}, 640, 480)
	defer tt.Close()

	// Verify initial synchronous hydration from persistSig.
	if !tt.HasExactText("committed:Seed question") || !tt.HasExactText("committed:Seed answer") {
		t.Fatalf("initial WithStateSignal hydration missing: %v", tt.Texts())
	}

	if err := chat.Send("Diagnose api-prod"); err != nil {
		t.Fatal(err)
	}
	<-streamStarted

	// Send first token so active slots mount once, then clear remake baseline and stream 50 tokens!
	tokenGate <- "Hello"
	for !tt.HasExactText("stream:Hello") {
		tt.Frame()
	}
	baselineRemakes := len(tt.Remakes())

	for i := range 50 {
		tokenGate <- fmt.Sprintf("-%d", i)
	}
	close(tokenGate)

	for !tt.HasText("stream:Hello-0-") || !tt.HasText("-49") {
		tt.Frame()
	}

	// CRITICAL 120FPS INVARIANT: Streaming 50 tokens into existing active slot must cause ZERO ui.For row remakes!
	if got := len(tt.Remakes()) - baselineRemakes; got != 0 {
		t.Fatalf("expected 0 row remakes during 50-token stream, got %d (%v)", got, tt.Remakes()[baselineRemakes:])
	}
	if !tt.HasExactText("reason:Inspecting traces") {
		t.Fatalf("missing streaming reasoning: %v", tt.Texts())
	}

	// Late external write to persistSig AFTER user already called Send must NOT clobber active conversation!
	persistSig.Set(ai.Snapshot{
		Schema:   1,
		Revision: 999,
		ThreadID: "th-ui",
		Messages: []ai.Message{{ID: "clobber", Rev: 1, Role: ai.RoleUser, Parts: []ai.Part{ai.TextPart("CLOBBER")}}},
	})
	tt.Frame()
	if tt.HasExactText("committed:CLOBBER") {
		t.Fatal("stale async hydration clobbered session after local Send")
	}

	// Complete the turn and verify structured output + persisted snapshot update.
	close(finishGate)
	for !tt.HasExactText("phase:Idle") {
		tt.Frame()
	}
	if !tt.HasExactText("struct:Ready:api-prod:34") {
		t.Fatalf("expected decoded structured output, got %v", tt.Texts())
	}
	if len(persistSig.Peek().Messages) != 4 {
		t.Fatalf("persistSig not updated on turn commit: len=%d", len(persistSig.Peek().Messages))
	}

	show.Set(false)
	tt.Frame()
	assertCleanTester(t, tt)
}

func TestUseSessionSurvivesViewSwitchWithoutClosingSession(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	sess := ai.NewSession(ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			started <- struct{}{}
			_ = yield(ai.TextDelta("Background "), nil)
			<-gate
			_ = yield(ai.TextDelta("completed!"), nil) &&
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
		}
	}))
	defer sess.Close()

	mounted := ui.NewSignal(true)
	var view *ai.ChatView
	tt := ui.NewTester(func() {
		ui.Show(mounted, func() {
			view = ai.UseSession(sess)
			ui.Text(view.StreamingText().Get)
		})
	}, 400, 200)
	defer tt.Close()

	if err := view.Send("Run in background"); err != nil {
		t.Fatal(err)
	}
	<-started

	// Unmount the view (simulating switching sidebar threads in AIWorkbench).
	mounted.Set(false)
	tt.Frame()

	// Session must STILL complete in the background!
	close(gate)
	if err := sess.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	msgs := sess.Committed()
	if len(msgs) != 2 || msgs[1].Text() != "Background completed!" {
		t.Fatalf("UseSession unmount prematurely aborted shared Session: %+v", msgs)
	}

	// Remounting UseSession must immediately reflect the completed transcript cleanly.
	mounted.Set(true)
	tt.Frame()
	if len(view.Committed()) != 2 {
		t.Fatalf("remounted UseSession missing committed messages")
	}
	assertCleanTester(t, tt)
}

type slowChunkReader struct {
	chunks [][]byte
	idx    int
}

func (r *slowChunkReader) Read(p []byte) (int, error) {
	if r.idx >= len(r.chunks) {
		return 0, io.EOF
	}
	n := copy(p, r.chunks[r.idx])
	if n < len(r.chunks[r.idx]) {
		r.chunks[r.idx] = r.chunks[r.idx][n:]
	} else {
		r.idx++
	}
	return n, nil
}

func TestReadSSEMultiReadBoundarySplitting(t *testing.T) {
	// Split a frame byte-by-byte across tiny Read calls to guard CRLF and colon boundary handling.
	r := &slowChunkReader{
		chunks: [][]byte{
			[]byte("id: "),
			[]byte("42\r"),
			[]byte("\ndata:"),
			[]byte(" hello\r\n\r"),
			[]byte("\n"),
		},
	}
	var got []ai.SSEFrame
	for f, err := range ai.ReadSSE(context.Background(), r) {
		if err != nil {
			t.Fatal(err)
		}
		f.Data = slices.Clone(f.Data)
		got = append(got, f)
	}
	if len(got) != 1 || got[0].ID != "42" || string(got[0].Data) != "hello" {
		t.Fatalf("unexpected split-read frame: %+v", got)
	}
}

func TestBusyPoliciesAndPreBoundSlotReaders(t *testing.T) {
	// 1. BusyReject vs BusyQueue vs BusyInterrupt
	gate := make(chan struct{})
	started := make(chan string, 4)
	tr := ai.TransportFunc(func(ctx context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		userText := req.Messages[len(req.Messages)-1].Text()
		return func(yield func(ai.Event, error) bool) {
			started <- userText
			if userText == "first" {
				select {
				case <-ctx.Done():
					return
				case <-gate:
				}
			}
			_ = yield(ai.TextDelta("ack:"+userText), nil) &&
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
		}
	})

	rejectSess := ai.NewSession(tr, ai.SessionOptions{WhenBusy: ai.BusyReject})
	defer rejectSess.Close()
	if err := rejectSess.Send("first"); err != nil {
		t.Fatal(err)
	}
	<-started
	if err := rejectSess.Send("second"); !errors.Is(err, ai.ErrBusy) {
		t.Fatalf("expected ErrBusy, got %v", err)
	}
	close(gate)
	_ = rejectSess.Wait(context.Background())

	gate2 := make(chan struct{})
	queueSess := ai.NewSession(ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		userText := req.Messages[len(req.Messages)-1].Text()
		return func(yield func(ai.Event, error) bool) {
			started <- userText
			if userText == "q1" {
				<-gate2
			}
			_ = yield(ai.TextDelta("done:"+userText), nil) &&
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
		}
	}), ai.SessionOptions{WhenBusy: ai.BusyQueue, MaxQueued: 1})
	defer queueSess.Close()

	_ = queueSess.Send("q1")
	<-started
	if err := queueSess.Send("q2"); err != nil {
		t.Fatalf("BusyQueue enqueue failed: %v", err)
	}
	if err := queueSess.Send("q3"); !errors.Is(err, ai.ErrBusy) {
		t.Fatalf("expected ErrBusy when MaxQueued reached, got %v", err)
	}
	close(gate2)
	// Wait for q2 to start and finish.
	if got := <-started; got != "q2" {
		t.Fatalf("expected queued q2 to drain, got %q", got)
	}
	_ = queueSess.Wait(context.Background())
	if len(queueSess.Committed()) != 4 {
		t.Fatalf("expected 4 committed messages after queue drain, got %d", len(queueSess.Committed()))
	}

	// 2. Pre-bound SlotText(0) and deferred SlotText(5) mounted while Idle before Send().
	holdUI := make(chan struct{})
	uiStarted := make(chan struct{}, 1)
	var chat *ai.ChatView
	tt := ui.NewTester(func() {
		chat = ai.UseChat(ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				for i := range 6 {
					_ = yield(ai.TextStart(fmt.Sprintf("m-%d", i)), nil) &&
						yield(ai.TextDelta(fmt.Sprintf("seg%d", i)), nil)
				}
				uiStarted <- struct{}{}
				<-holdUI
				_ = yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
			}
		}), ai.SessionOptions{})
		s0 := chat.SlotText(0)
		s5 := chat.SlotText(5)
		ui.Text(func() string { return "s0:" + s0.Get() })
		ui.Text(func() string { return "s5:" + s5.Get() })
	}, 320, 160)
	defer tt.Close()

	if !tt.HasExactText("s0:") || !tt.HasExactText("s5:") {
		t.Fatalf("expected empty pre-bound slots, got %v", tt.Texts())
	}
	_ = chat.Send("multi-slot")
	<-uiStarted
	for !tt.HasExactText("s5:seg5") {
		tt.Frame()
	}
	if !tt.HasExactText("s0:seg0") || !tt.HasExactText("s5:seg5") {
		t.Fatalf("pre-bound slot readers did not wake on stream: %v", tt.Texts())
	}
	close(holdUI)
	for chat.PeekStatus().Phase != ai.PhaseIdle {
		tt.Frame()
	}
	tt.Frame()
	if !tt.HasExactText("s0:") || !tt.HasExactText("s5:") {
		t.Fatalf("slot readers did not reset after commit: %v", tt.Texts())
	}
	assertCleanTester(t, tt)
}

func TestReviewRegression1_NoDuplicateMessageIDsAfterHydrateOrInit(t *testing.T) {
	tr := ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		last := req.Messages[len(req.Messages)-1].Text()
		return func(yield func(ai.Event, error) bool) {
			_ = yield(ai.TextDelta("reply:"+last), nil) &&
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 2, OutputTokens: 3}), nil)
		}
	})

	s1 := ai.NewSession(tr)
	defer s1.Close()
	if err := s1.Send("first"); err != nil {
		t.Fatal(err)
	}
	if err := s1.Wait(context.Background()); err != nil {
		t.Fatal(err)
	}
	snap := s1.Snapshot()

	assertUniqueIDs := func(t *testing.T, msgs []ai.Message) {
		t.Helper()
		seen := make(map[string]bool, len(msgs))
		for _, m := range msgs {
			if m.ID == "" {
				t.Fatalf("empty message ID in %+v", msgs)
			}
			if seen[m.ID] {
				t.Fatalf("duplicate message ID %q in transcript %+v", m.ID, msgs)
			}
			seen[m.ID] = true
		}
	}

	t.Run("InitialSnapshot", func(t *testing.T) {
		s2 := ai.NewSession(tr, ai.SessionOptions{InitialSnapshot: &snap})
		defer s2.Close()
		if err := s2.Send("second"); err != nil {
			t.Fatal(err)
		}
		if err := s2.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		msgs := s2.Committed()
		if len(msgs) != 4 {
			t.Fatalf("expected 4 messages, got %d", len(msgs))
		}
		assertUniqueIDs(t, msgs)

		// Editing the second user message must keep turn 1 intact.
		secondUserID := msgs[2].ID
		if err := s2.EditText(secondUserID, "second-edited"); err != nil {
			t.Fatal(err)
		}
		if err := s2.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		after := s2.Committed()
		if len(after) != 4 || after[0].Text() != "first" || after[3].Text() != "reply:second-edited" {
			t.Fatalf("EditText corrupted history due to ID collision: %+v", after)
		}
		assertUniqueIDs(t, after)
	})

	t.Run("Hydrate", func(t *testing.T) {
		s3 := ai.NewSession(tr)
		defer s3.Close()
		if !s3.Hydrate(snap) {
			t.Fatal("Hydrate returned false")
		}
		if err := s3.Send("second"); err != nil {
			t.Fatal(err)
		}
		if err := s3.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		assertUniqueIDs(t, s3.Committed())
	})

	t.Run("InitialMessagesWithHighSuffixAndBlankID", func(t *testing.T) {
		s4 := ai.NewSession(tr, ai.SessionOptions{
			InitialMessages: []ai.Message{
				{ID: "", Role: ai.RoleSystem, Parts: []ai.Part{ai.TextPart("sys")}},
				{ID: "m-1", Role: ai.RoleUser, Parts: []ai.Part{ai.TextPart("seed")}},
				{ID: "a-10", Role: ai.RoleAssistant, Parts: []ai.Part{ai.TextPart("ack")}},
			},
		})
		defer s4.Close()
		if err := s4.Send("after-10"); err != nil {
			t.Fatal(err)
		}
		if err := s4.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		assertUniqueIDs(t, s4.Committed())
	})
}

func TestReviewRegression2_SnapshotHydratePreservesPausedBatchState(t *testing.T) {
	type inArg struct {
		X int `json:"x"`
	}
	makeTools := func(autoRuns, manualRuns *atomic.Int32) []ai.Tool {
		autoTool := ai.DefineTool(ai.ToolSpec[inArg, int]{
			Name:     "auto_tool",
			Approval: ai.AutoApprove,
			Execute: func(_ context.Context, in inArg) (int, error) {
				autoRuns.Add(1)
				return in.X * 10, nil
			},
		})
		manualTool := ai.DefineTool(ai.ToolSpec[inArg, int]{
			Name:     "manual_tool",
			Approval: ai.RequireApproval,
			Execute: func(_ context.Context, in inArg) (int, error) {
				manualRuns.Add(1)
				return in.X + 1, nil
			},
		})
		return []ai.Tool{autoTool, manualTool}
	}

	t.Run("MixedAutoApproveAndRequireApproval", func(t *testing.T) {
		var autoRuns, manualRuns atomic.Int32
		var step2Req ai.Request
		tr := ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				if req.Step == 1 {
					_ = yield(ai.ToolCallStart("c1", "auto_tool"), nil) &&
						yield(ai.ToolCallDone("c1", json.RawMessage(`{"x":3}`)), nil) &&
						yield(ai.ToolCallStart("c2", "manual_tool"), nil) &&
						yield(ai.ToolCallDone("c2", json.RawMessage(`{"x":5}`)), nil) &&
						yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{}), nil)
					return
				}
				step2Req = req
				_ = yield(ai.TextDelta("done-mixed"), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
			}
		})

		s1 := ai.NewSession(tr, ai.SessionOptions{Tools: makeTools(&autoRuns, &manualRuns)})
		defer s1.Close()
		if err := s1.Send("run mixed"); err != nil {
			t.Fatal(err)
		}
		if err := s1.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		snap := s1.Snapshot()

		s2 := ai.NewSession(tr, ai.SessionOptions{Tools: makeTools(&autoRuns, &manualRuns)})
		defer s2.Close()
		if !s2.Hydrate(snap) {
			t.Fatal("Hydrate failed")
		}
		if err := s2.ApproveTool("c2"); err != nil {
			t.Fatal(err)
		}
		if err := s2.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		if autoRuns.Load() != 1 || manualRuns.Load() != 1 {
			t.Fatalf("expected auto=1 and manual=1 runs after hydrate, got auto=%d manual=%d", autoRuns.Load(), manualRuns.Load())
		}
		asst := step2Req.Messages[len(step2Req.Messages)-1]
		var results []string
		for _, p := range asst.Parts {
			if p.Kind == ai.PartToolResult {
				results = append(results, p.ID+":"+string(p.Output))
			}
		}
		if !slices.Equal(results, []string{"c1:30", "c2:6"}) {
			t.Fatalf("expected ordered tool results [c1:30 c2:6], got %v", results)
		}
	})

	t.Run("PartialDenialAndServerDecisionPersistedAcrossRestart", func(t *testing.T) {
		var autoRuns, manualRuns atomic.Int32
		var step2Req ai.Request
		tr := ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				if req.Step == 1 {
					_ = yield(ai.ToolCallStart("c1", "manual_tool"), nil) &&
						yield(ai.ToolCallDone("c1", json.RawMessage(`{"x":1}`)), nil) &&
						yield(ai.ToolCallStart("c2", "manual_tool"), nil) &&
						yield(ai.ToolCallDone("c2", json.RawMessage(`{"x":2}`)), nil) &&
						yield(ai.ToolCallStart("c3", "srv_tool"), nil) &&
						yield(ai.ToolCallDone("c3", json.RawMessage(`{"k":"v"}`)), nil) &&
						yield(ai.RunFinish(ai.FinishInterrupt, ai.Usage{}), nil)
					return
				}
				step2Req = req
				_ = yield(ai.TextDelta("done-partial"), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
			}
		})

		s1 := ai.NewSession(tr, ai.SessionOptions{Tools: makeTools(&autoRuns, &manualRuns)})
		defer s1.Close()
		if err := s1.Send("run partial"); err != nil {
			t.Fatal(err)
		}
		if err := s1.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		// Decide c1 (deny) and c3 (server-owned approve with edited args) before snapshot!
		if err := s1.DenyTool("c1", "nope"); err != nil {
			t.Fatal(err)
		}
		if err := s1.ApproveToolWithArgs("c3", json.RawMessage(`{"k":"edited"}`)); err != nil {
			t.Fatal(err)
		}

		raw, err := json.Marshal(s1.Snapshot())
		if err != nil {
			t.Fatalf("Snapshot marshal failed: %v", err)
		}
		var restored ai.Snapshot
		if err := json.Unmarshal(raw, &restored); err != nil {
			t.Fatalf("Snapshot unmarshal failed: %v", err)
		}

		s2 := ai.NewSession(tr, ai.SessionOptions{Tools: makeTools(&autoRuns, &manualRuns)})
		defer s2.Close()
		if !s2.Hydrate(restored) {
			t.Fatal("Hydrate failed")
		}
		if err := s2.ApproveTool("c2"); err != nil {
			t.Fatal(err)
		}
		if err := s2.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}

		asst := step2Req.Messages[len(step2Req.Messages)-1]
		var resultIDs []string
		for _, p := range asst.Parts {
			if p.Kind == ai.PartToolResult {
				resultIDs = append(resultIDs, p.ID+":"+p.Outcome.String())
			}
		}
		if !slices.Equal(resultIDs, []string{"c1:Denied", "c2:OK"}) {
			t.Fatalf("expected ordered results [c1:Denied c2:OK], got %v (parts=%+v)", resultIDs, asst.Parts)
		}
		if len(step2Req.Approvals) != 1 || step2Req.Approvals[0].CallID != "c3" || !step2Req.Approvals[0].Approved || string(step2Req.Approvals[0].Args) != `{"k":"edited"}` {
			t.Fatalf("expected persisted server decision for c3, got %+v", step2Req.Approvals)
		}
	})

	t.Run("FallbackSnapshotWithApprovalsOnly", func(t *testing.T) {
		var autoRuns, manualRuns atomic.Int32
		tr := ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				_ = yield(ai.TextDelta("resumed-fallback"), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
			}
		})
		s := ai.NewSession(tr, ai.SessionOptions{Tools: makeTools(&autoRuns, &manualRuns)})
		defer s.Close()
		ok := s.Hydrate(ai.Snapshot{
			Schema:   1,
			ThreadID: "fallback",
			Messages: []ai.Message{
				{ID: "u-1", Rev: 1, Role: ai.RoleUser, Parts: []ai.Part{ai.TextPart("do it")}},
			},
			Approvals: []ai.ApprovalRequest{
				{CallID: "c1", MessageID: "a-2", ToolName: "manual_tool", Args: json.RawMessage(`{"x":9}`)},
			},
		})
		if !ok {
			t.Fatal("Hydrate failed")
		}
		if err := s.ApproveTool("c1"); err != nil {
			t.Fatal(err)
		}
		if err := s.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		if manualRuns.Load() != 1 {
			t.Fatalf("expected fallback hydrated approval to execute manual_tool once, got %d", manualRuns.Load())
		}
	})
}

func TestReviewRegression3_ContextClockConcurrentToolRace(t *testing.T) {
	toolStarted := make(chan struct{}, 2)
	releaseTools := make(chan struct{})

	makeSlowTool := func(name string) ai.Tool {
		return ai.DefineTool(ai.ToolSpec[struct{}, string]{
			Name: name,
			Execute: func(_ context.Context, _ struct{}) (string, error) {
				toolStarted <- struct{}{}
				<-releaseTools
				return "ok", nil
			},
		})
	}

	var chat *ai.ChatView
	tt := ui.NewTester(func() {
		clk := ai.ContextClock(ui.Current())
		chat = ai.UseChat(ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				if req.Step == 1 {
					_ = yield(ai.ToolCallStart("c1", "slow_a"), nil) &&
						yield(ai.ToolCallDone("c1", json.RawMessage(`{}`)), nil) &&
						yield(ai.ToolCallStart("c2", "slow_b"), nil) &&
						yield(ai.ToolCallDone("c2", json.RawMessage(`{}`)), nil) &&
						yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{}), nil)
					return
				}
				_ = yield(ai.TextDelta("clock-clean"), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
			}
		}), ai.SessionOptions{
			Clock: clk,
			Tools: []ai.Tool{makeSlowTool("slow_a"), makeSlowTool("slow_b")},
		})
		ui.Text(chat.StreamingText().Get)
	}, 320, 160)
	defer tt.Close()

	if err := chat.Send("test clock race"); err != nil {
		t.Fatal(err)
	}
	<-toolStarted
	<-toolStarted
	for range 8 {
		tt.Advance(10 * time.Millisecond)
		tt.Frame()
	}
	close(releaseTools)
	for chat.PeekStatus().Phase != ai.PhaseIdle {
		tt.Advance(5 * time.Millisecond)
		tt.Frame()
	}
	tt.Frame()
	if msgs := chat.Committed(); len(msgs) != 2 || msgs[1].Text() != "clock-clean" {
		t.Fatalf("unexpected committed messages: %+v", msgs)
	}
	assertCleanTester(t, tt)
}

func TestReviewRegression4_MalformedJSONArgsAndMidStreamStopValidSnapshot(t *testing.T) {
	t.Run("RejectInvalidEditedArgsBeforeMutation", func(t *testing.T) {
		tool := ai.DefineTool(ai.ToolSpec[struct {
			City string `json:"city"`
		}, string]{
			Name:     "weather",
			Approval: ai.RequireApproval,
			Execute: func(_ context.Context, in struct {
				City string `json:"city"`
			}) (string, error) {
				return "sunny:" + in.City, nil
			},
		})
		s := ai.NewSession(ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				if req.Step == 1 {
					_ = yield(ai.ToolCallStart("c1", "weather"), nil) &&
						yield(ai.ToolCallDone("c1", json.RawMessage(`{"city":"Tokyo"}`)), nil) &&
						yield(ai.ToolCallStart("c2", "weather"), nil) &&
						yield(ai.ToolCallDone("c2", json.RawMessage(`{"city":"Osaka"}`)), nil) &&
						yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{}), nil)
					return
				}
				_ = yield(ai.TextDelta("done"), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
			}
		}), ai.SessionOptions{Tools: []ai.Tool{tool}})
		defer s.Close()

		_ = s.Send("check")
		_ = s.Wait(context.Background())

		if err := s.ApproveToolWithArgs("c1", json.RawMessage("{invalid")); err == nil {
			t.Fatal("expected ApproveToolWithArgs to reject malformed JSON")
		}
		if len(s.PendingApprovals()) != 2 {
			t.Fatalf("malformed ApproveToolWithArgs mutated PendingApprovals: %+v", s.PendingApprovals())
		}
		if _, err := json.Marshal(s.Snapshot()); err != nil {
			t.Fatalf("Snapshot marshal failed after rejected ApproveToolWithArgs: %v", err)
		}
		// Now approve c1 with valid edited JSON and c2 normally.
		if err := s.ApproveToolWithArgs("c1", json.RawMessage(`{"city":"Kyoto"}`)); err != nil {
			t.Fatalf("subsequent valid ApproveToolWithArgs failed: %v", err)
		}
		if err := s.ApproveTool("c2"); err != nil {
			t.Fatal(err)
		}
		if err := s.Wait(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := json.Marshal(s.Snapshot()); err != nil {
			t.Fatalf("final Snapshot marshal failed: %v", err)
		}
	})

	t.Run("MidStreamStopAndFailWithPartialJSONNeverBreakSnapshotMarshal", func(t *testing.T) {
		ready := make(chan struct{}, 1)
		hold := make(chan struct{})
		s := ai.NewSession(ai.TransportFunc(func(ctx context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				_ = yield(ai.ToolCallStart("c1", "fn"), nil) &&
					yield(ai.ToolCallDelta("c1", `{"city":`), nil) &&
					yield(ai.DataDelta("application/json", `{"partial":`), nil)
				ready <- struct{}{}
				select {
				case <-ctx.Done():
				case <-hold:
				}
			}
		}))
		defer s.Close()

		_ = s.Send("partial stop")
		<-ready
		s.Stop()
		close(hold)
		if _, err := json.Marshal(s.Snapshot()); err != nil {
			t.Fatalf("Snapshot marshal failed after mid-stream Stop on partial JSON: %v", err)
		}

		// Also verify mid-stream transport failure with partial JSON.
		sFail := ai.NewSession(ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				_ = yield(ai.ToolCallStart("c1", "fn"), nil) &&
					yield(ai.ToolCallDelta("c1", `{"broken`), nil) &&
					yield(ai.DataDelta("application/json", `{"broken`), nil)
				yield(ai.Event{}, errors.New("boom"))
			}
		}))
		defer sFail.Close()
		_ = sFail.Send("partial fail")
		_ = sFail.Wait(context.Background())
		if _, err := json.Marshal(sFail.Snapshot()); err != nil {
			t.Fatalf("Snapshot marshal failed after mid-stream error on partial JSON: %v", err)
		}
	})
}

func TestReviewRegression5_UnpairedToolCallCancelledOnNonToolFinish(t *testing.T) {
	for _, fin := range []ai.FinishReason{ai.FinishLength, ai.FinishContentFilter, ai.FinishStop} {
		s := ai.NewSession(ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				_ = yield(ai.ToolCallStart("c1", "fn"), nil) &&
					yield(ai.ToolCallDelta("c1", `{"a":1}`), nil) &&
					yield(ai.RunFinish(fin, ai.Usage{}), nil)
			}
		}))
		_ = s.Send("go")
		_ = s.Wait(context.Background())
		msgs := s.Committed()
		s.Close()
		if len(msgs) != 2 {
			t.Fatalf("finish=%v: expected 2 messages, got %d", fin, len(msgs))
		}
		var calls, results int
		for _, p := range msgs[1].Parts {
			switch p.Kind {
			case ai.PartToolCall:
				calls++
				if p.Outcome != ai.OutcomeCancelled {
					t.Fatalf("finish=%v: expected cancelled tool call outcome, got %v", fin, p.Outcome)
				}
			case ai.PartToolResult:
				results++
			}
		}
		if calls != 1 || results != 1 {
			t.Fatalf("finish=%v: unpaired tool call committed (calls=%d results=%d parts=%+v)", fin, calls, results, msgs[1].Parts)
		}
	}
}

func TestReviewRegression6_UseStructuredStaysStreamingDuringAwaitingApproval(t *testing.T) {
	type report struct {
		OK bool `json:"ok"`
	}
	gateTool := ai.DefineTool(ai.ToolSpec[struct{}, string]{
		Name:     "gate",
		Approval: ai.RequireApproval,
		Execute: func(_ context.Context, _ struct{}) (string, error) {
			return "approved", nil
		},
	})

	var chat *ai.ChatView
	var structured ui.Reader[ai.StructuredResult[report]]
	tt := ui.NewTester(func() {
		chat = ai.UseChat(ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			return func(yield func(ai.Event, error) bool) {
				if req.Step == 1 {
					_ = yield(ai.TextDelta("Let me run gate first."), nil) &&
						yield(ai.ToolCallStart("c1", "gate"), nil) &&
						yield(ai.ToolCallDone("c1", json.RawMessage(`{}`)), nil) &&
						yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{}), nil)
					return
				}
				_ = yield(ai.DataEvent("application/json", json.RawMessage(`{"ok":true}`)), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
			}
		}), ai.SessionOptions{Tools: []ai.Tool{gateTool}})
		structured = ai.UseStructured[report](chat)
		ui.Text(func() string { return "phase:" + structured.Get().Phase.String() })
	}, 320, 160)
	defer tt.Close()

	_ = chat.Send("generate report")
	for chat.PeekStatus().Phase != ai.PhaseAwaitingApproval {
		tt.Frame()
	}
	tt.Frame()
	if got := structured.Peek().Phase; got != ai.StructuredStreaming {
		t.Fatalf("expected StructuredStreaming during PhaseAwaitingApproval, got %v (err=%v)", got, structured.Peek().Err)
	}
	if err := chat.ApproveTool("c1"); err != nil {
		t.Fatal(err)
	}
	for chat.PeekStatus().Phase != ai.PhaseIdle {
		tt.Frame()
	}
	tt.Frame()
	if got := structured.Peek(); got.Phase != ai.StructuredReady || !got.Value.OK {
		t.Fatalf("expected StructuredReady with OK=true, got %+v", got)
	}
	assertCleanTester(t, tt)
}

func TestReviewRegression7_WithStateSignalAsyncHydrationNoWriteEcho(t *testing.T) {
	persistSig := ui.NewSignalFunc(ai.Snapshot{}, ai.Snapshot.Equal)
	writes := 0
	var chat *ai.ChatView
	tt := ui.NewTester(func() {
		first := true
		ui.WatchFunc(persistSig.Get, func(_, _ ai.Snapshot) {
			if first {
				first = false
				return
			}
			writes++
		}, ai.Snapshot.Equal)
		chat = ai.UseChat(ai.TransportFunc(func(_ context.Context, _ ai.Request) iter.Seq2[ai.Event, error] {
			return func(_ func(ai.Event, error) bool) {}
		}), ai.SessionOptions{Model: "hydrogen-4"}, ai.WithStateSignal(persistSig))
		ui.Text(func() string { return fmt.Sprintf("n:%d", len(chat.CommittedRefs().Get())) })
	}, 320, 160)
	defer tt.Close()

	// Async hydration arrives externally (e.g. IndexedDB read finishing with empty Model & Revision 0).
	persistSig.Set(ai.Snapshot{
		Schema:   1,
		ThreadID: "async-t",
		Messages: []ai.Message{
			{ID: "u-1", Rev: 1, Role: ai.RoleUser, Parts: []ai.Part{ai.TextPart("restored")}},
			{ID: "a-2", Rev: 1, Role: ai.RoleAssistant, Parts: []ai.Part{ai.TextPart("answer")}},
		},
	})
	tt.Frame()
	tt.Frame()

	if !tt.HasExactText("n:2") {
		t.Fatalf("expected hydrated messages in UI, got %v", tt.Texts())
	}
	if writes != 1 {
		t.Fatalf("expected exactly 1 persistSig transition (external load, 0 echo writes), got %d", writes)
	}
	assertCleanTester(t, tt)
}

func TestReviewRegression8_CallbacksRunOutsideSessionMutex(t *testing.T) {
	var sess *ai.Session
	checkTool := ai.DefineTool(ai.ToolSpec[struct {
		Danger bool `json:"danger"`
	}, string]{
		Name: "guarded",
		NeedsApproval: func(in struct {
			Danger bool `json:"danger"`
		}) bool {
			// Re-entrant Session reads must not deadlock!
			_ = sess.Model()
			_ = sess.ThreadID()
			_ = sess.Status()
			_ = sess.Committed()
			return in.Danger
		},
		Execute: func(_ context.Context, _ struct {
			Danger bool `json:"danger"`
		}) (string, error) {
			return "ran", nil
		},
	})

	sess = ai.NewSession(ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		return func(yield func(ai.Event, error) bool) {
			if req.Step == 1 {
				_ = yield(ai.ToolCallStart("c1", "guarded"), nil) &&
					yield(ai.ToolCallDone("c1", json.RawMessage(`{"danger":false}`)), nil) &&
					yield(ai.RunFinish(ai.FinishToolCalls, ai.Usage{}), nil)
				return
			}
			_ = yield(ai.TextDelta("no-deadlock"), nil) &&
				yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
		}
	}), ai.SessionOptions{
		Model: "hydrogen-4",
		Tools: []ai.Tool{checkTool},
		PrepareMessages: func(history []ai.Message) []ai.Message {
			// Re-entrant Session reads must not deadlock!
			_ = sess.Model()
			_ = sess.ThreadID()
			_ = sess.Usage()
			_ = sess.Status()
			_ = sess.Committed()
			return history
		},
	})
	defer sess.Close()

	if err := sess.Send("test callbacks"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := sess.Wait(ctx); err != nil {
		t.Fatalf("Session deadlocked in user callback: %v", err)
	}
	if msgs := sess.Committed(); len(msgs) != 2 || msgs[1].Text() != "no-deadlock" {
		t.Fatalf("unexpected committed messages: %+v", msgs)
	}
}

func TestReviewRegression9_EventJSONRoundtripUsageAddAndChatViewEdit(t *testing.T) {
	// 1. Event json.Marshal -> DecodeJSONEvent roundtrip across kinds and finish reasons.
	samples := []ai.Event{
		ai.RunStart("run-1", "a-2"),
		ai.ReasoningDelta("thinking..."),
		ai.ReasoningDone("sig-1", true),
		ai.TextStart("a-2"),
		ai.TextDelta("hello"),
		ai.TextDone(),
		ai.ToolCallStart("c1", "weather"),
		ai.ToolCallDelta("c1", `{"city":"Tokyo"}`),
		ai.ToolCallDone("c1", json.RawMessage(`{"city":"Tokyo"}`)),
		ai.ToolResultEvent("c1", "weather", json.RawMessage(`"sunny"`), false),
		ai.DataEvent("application/json", json.RawMessage(`{"ok":true}`)),
		ai.SourceEvent("s1", "Docs", "https://example.com", "snippet"),
		ai.AttachmentEvent("pic.png", "image/png", "", []byte{1, 2, 3}),
		ai.UsageEvent(ai.Usage{InputTokens: 4, OutputTokens: 6, TotalTokens: 10}),
		ai.RunFinish(ai.FinishToolCalls, ai.Usage{InputTokens: 4, OutputTokens: 6, TotalTokens: 10}),
		ai.RunFinish(ai.FinishLength, ai.Usage{}),
		ai.RunFinish(ai.FinishContentFilter, ai.Usage{}),
		ai.RunFinish(ai.FinishInterrupt, ai.Usage{}),
		ai.RunFinish(ai.FinishStop, ai.Usage{}),
	}
	for i, orig := range samples {
		encoded, err := json.Marshal(orig)
		if err != nil {
			t.Fatalf("sample[%d] (%v) Marshal failed: %v", i, orig.Kind, err)
		}
		decoded, err := ai.DecodeJSONEvent(encoded)
		if err != nil {
			t.Fatalf("sample[%d] (%v) DecodeJSONEvent(%s) failed: %v", i, orig.Kind, encoded, err)
		}
		if decoded.Kind != orig.Kind || decoded.Finish != orig.Finish || decoded.Delta != orig.Delta || decoded.PartID != orig.PartID || decoded.Usage != orig.Usage {
			t.Fatalf("sample[%d] roundtrip mismatch: got %+v, want %+v", i, decoded, orig)
		}
	}

	// 2. Usage.Add when one side has explicit TotalTokens > 0 and the other has TotalTokens == 0.
	u1 := ai.Usage{InputTokens: 10, OutputTokens: 20, TotalTokens: 30}
	u2 := ai.Usage{InputTokens: 5, OutputTokens: 15}
	sum := u1.Add(u2)
	if sum.TotalTokens != 50 || sum.InputTokens != 15 || sum.OutputTokens != 35 {
		t.Fatalf("unexpected Usage.Add total: %+v", sum)
	}

	// 3. ChatView.Edit multi-part user edit & regeneration.
	var chat *ai.ChatView
	tt := ui.NewTester(func() {
		chat = ai.UseChat(ai.TransportFunc(func(_ context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
			last := req.Messages[len(req.Messages)-1]
			return func(yield func(ai.Event, error) bool) {
				_ = yield(ai.TextDelta(fmt.Sprintf("parts:%d:%s", len(last.Parts), last.Text())), nil) &&
					yield(ai.RunFinish(ai.FinishStop, ai.Usage{}), nil)
			}
		}), ai.SessionOptions{})
		ui.Text(func() string {
			msgs := chat.Committed()
			if len(msgs) == 0 {
				return "empty"
			}
			return msgs[len(msgs)-1].Text()
		})
	}, 320, 160)
	defer tt.Close()

	if err := chat.Send("initial"); err != nil {
		t.Fatal(err)
	}
	for chat.PeekStatus().Phase != ai.PhaseIdle {
		tt.Frame()
	}
	tt.Frame()
	userID := chat.CommittedRefs().Peek()[0].ID
	if err := chat.Edit(userID, ai.TextPart("updated"), ai.AttachmentURLPart("doc.pdf", "application/pdf", "https://example.com/doc.pdf")); err != nil {
		t.Fatal(err)
	}
	for chat.PeekStatus().Phase != ai.PhaseIdle {
		tt.Frame()
	}
	tt.Frame()
	if !tt.HasExactText("parts:2:updated") {
		t.Fatalf("ChatView.Edit did not regenerate with multi-part message: %v", tt.Texts())
	}
	assertCleanTester(t, tt)
}
