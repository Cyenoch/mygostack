package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Cyenoch/mygoicons/lucide"
	"github.com/Cyenoch/mygostack/ai"
	"github.com/Cyenoch/mygostack/history"
	kit "github.com/Cyenoch/mygoui"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

type aiMetricsInput struct {
	Service string `json:"service"`
}

func (aiMetricsInput) ToolSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"service":{"type":"string","description":"Service identifier"}},"required":["service"],"additionalProperties":false}`)
}

func (aiMetricsInput) ToolMetadata() (string, string) {
	return "query_metrics", "Read live connection pool saturation and p99 tail latency."
}

type aiMetricsOutput struct {
	Service     string `json:"service"`
	P99Ms       int    `json:"p99_ms"`
	ActiveConns int    `json:"active_conns"`
	PoolLimit   int    `json:"pool_limit"`
}

type aiPatchInput struct {
	Service  string `json:"service"`
	MaxConns int    `json:"max_conns"`
	Strategy string `json:"strategy"`
}

func (aiPatchInput) ToolSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{"service":{"type":"string"},"max_conns":{"type":"integer","minimum":16,"maximum":2048},"strategy":{"type":"string","enum":["canary","rolling"]}},"required":["service","max_conns","strategy"],"additionalProperties":false}`)
}

func (aiPatchInput) ToolMetadata() (string, string) {
	return "apply_config_patch", "Update PgBouncer pool capacity using a canary or rolling rollout."
}

type aiPatchOutput struct {
	Service  string `json:"service"`
	MaxConns int    `json:"max_conns"`
	Strategy string `json:"strategy"`
	Applied  bool   `json:"applied"`
}

type sseScriptChunk struct {
	raw   []byte
	delay time.Duration
}

type ssePacedReader struct {
	ctx    context.Context
	chunks []sseScriptChunk
	idx    int
	off    int
}

func (r *ssePacedReader) Read(p []byte) (int, error) {
	if r.idx >= len(r.chunks) {
		return 0, io.EOF
	}
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	cur := r.chunks[r.idx]
	if r.off == 0 && cur.delay > 0 {
		timer := time.NewTimer(cur.delay)
		select {
		case <-r.ctx.Done():
			timer.Stop()
			return 0, r.ctx.Err()
		case <-timer.C:
		}
	}
	n := copy(p, cur.raw[r.off:])
	r.off += n
	if r.off >= len(cur.raw) {
		r.idx++
		r.off = 0
	}
	return n, nil
}

func encodeSSEEventFrame(id string, ev ai.Event) []byte {
	payload, err := json.Marshal(ev)
	if err != nil {
		panic(err)
	}
	var buf bytes.Buffer
	if id != "" {
		buf.WriteString("id: ")
		buf.WriteString(id)
		buf.WriteByte('\n')
	}
	buf.WriteString("data: ")
	buf.Write(payload)
	buf.WriteString("\n\n")
	return buf.Bytes()
}

type aiScenarioSpec struct {
	label   string
	prompt  string
	summary string
}

var aiScenarios = [4]aiScenarioSpec{
	{
		label:   "Streaming & Reasoning",
		prompt:  "Stream root-cause analysis and remediation steps for checkout-api.",
		summary: "Streams reasoning and prose over ReadSSE with 0 committed row remounts.",
	},
	{
		label:   "Tool Approval Loop",
		prompt:  "Check live pool metrics and apply a pool-capacity patch for checkout-api.",
		summary: "Auto-runs query_metrics and pauses apply_config_patch for human approval.",
	},
	{
		label:   "Stop, Edit & Regenerate",
		prompt:  "Draft a detailed 6-step postmortem timeline for incident #402.",
		summary: "Abort mid-stream, rewrite the last prompt, or jump checkpoints via Undo/Redo.",
	},
	{
		label:   "Truncated Stream",
		prompt:  "Fetch multi-region replication lag report over SSE.",
		summary: "Injects a mid-line EOF frame so ReadSSE flags truncation for 1-click Retry.",
	},
}

func displayChatPhase(p ai.ChatPhase) string {
	switch p {
	case ai.PhaseIdle:
		return "Idle"
	case ai.PhaseConnecting:
		return "Connecting"
	case ai.PhaseStreaming:
		return "Streaming"
	case ai.PhaseAwaitingApproval:
		return "Approval"
	case ai.PhaseExecutingTools:
		return "Running"
	case ai.PhaseStopped:
		return "Stopped"
	case ai.PhaseFailed:
		return "Failed"
	default:
		return p.String()
	}
}

func buildInitialAISnapshot() ai.Snapshot {
	return ai.Snapshot{
		Schema:   1,
		Revision: 1,
		ThreadID: "incident-402",
		Model:    "hydrogen-4",
		Messages: []ai.Message{
			{
				ID:    "u-1",
				Rev:   1,
				Role:  ai.RoleUser,
				Parts: []ai.Part{ai.TextPart("Audit checkout-api latency spike in eu-central.")},
			},
			{
				ID:    "a-2",
				Rev:   1,
				Role:  ai.RoleAssistant,
				Model: "hydrogen-4",
				Parts: []ai.Part{
					ai.ReasoningPart("Correlating p99 tail latency against PgBouncer connection saturation..."),
					ai.TextPart("Pool wait time jumped to 184 ms after deploy v2.14. Select a scenario above or send a prompt to inspect live 120fps streaming and tool gates."),
				},
				Usage: ai.Usage{InputTokens: 18, OutputTokens: 42, ReasoningTokens: 12, TotalTokens: 60},
			},
		},
		Usage: ai.Usage{InputTokens: 18, OutputTokens: 42, ReasoningTokens: 12, TotalTokens: 60},
	}
}

func buildScenarioSSEChunks(req ai.Request, scenario int, burst bool, truncate bool) []sseScriptChunk {
	stepDelay := 16 * time.Millisecond
	if burst {
		stepDelay = 2 * time.Millisecond
	}

	var chunks []sseScriptChunk
	pushEvent := func(idx int, ev ai.Event, delay time.Duration) {
		chunks = append(chunks, sseScriptChunk{
			raw:   encodeSSEEventFrame(fmt.Sprintf("ev-%d-%d", req.Step, idx), ev),
			delay: delay,
		})
	}

	lastMsg := ai.Message{}
	if len(req.Messages) > 0 {
		lastMsg = req.Messages[len(req.Messages)-1]
	}

	// Step 2+ continuation after tool execution / approval decision.
	if req.Step >= 2 {
		denied := false
		canary := false
		for _, p := range lastMsg.Parts {
			if p.Kind == ai.PartToolResult && p.ToolName == "apply_config_patch" {
				if p.Outcome == ai.OutcomeDenied {
					denied = true
				}
				if bytes.Contains(p.Output, []byte(`"canary"`)) {
					canary = true
				}
			}
		}
		pushEvent(1, ai.RunStart(req.RunID, ""), 0)
		pushEvent(2, ai.TextStart(""), 0)
		var reply []string
		switch {
		case denied:
			reply = []string{
				"Telemetry confirmed 398 / 400 active connections. ",
				"Patch execution was denied during the freeze window; ",
				"a synthetic error tool result kept the transcript valid. ",
				"Scale read replicas manually once DBA sign-off clears.",
			}
		case canary:
			reply = []string{
				"Telemetry confirmed 398 / 400 active connections. ",
				"Applied edited canary patch (max_conns = 520); ",
				"p99 queue wait dropped from 184 ms to 19 ms with zero dropped requests.",
			}
		default:
			reply = []string{
				"Telemetry confirmed 398 / 400 active connections. ",
				"Applied rolling patch (max_conns = 640); ",
				"p99 queue wait dropped from 184 ms to 14 ms across all pods.",
			}
		}
		seq := 3
		for _, seg := range reply {
			pushEvent(seq, ai.TextDelta(seg), stepDelay)
			seq++
		}
		pushEvent(seq, ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 76, OutputTokens: 58, TotalTokens: 134}), 0)
		chunks = append(chunks, sseScriptChunk{raw: []byte("data: [DONE]\n\n")})
		return chunks
	}

	switch scenario {
	case 1: // Tool Approval Loop
		pushEvent(1, ai.RunStart(req.RunID, ""), 0)
		pushEvent(2, ai.ReasoningDelta("Need both live pool metrics and a staged PgBouncer capacity patch. "), 0)
		pushEvent(3, ai.ReasoningDelta("apply_config_patch mutates production config and requires human approval."), stepDelay)
		pushEvent(4, ai.ReasoningDone("sig-tools-1", false), 0)
		pushEvent(5, ai.TextStart(""), 0)
		pushEvent(6, ai.TextDelta("Checking live pool telemetry and staging a pool-capacity patch."), stepDelay)
		pushEvent(7, ai.ToolCallStart("call-metrics", "query_metrics"), stepDelay)
		pushEvent(8, ai.ToolCallDelta("call-metrics", `{"service":"checkout-api"}`), 0)
		pushEvent(9, ai.ToolCallDone("call-metrics", json.RawMessage(`{"service":"checkout-api"}`)), 0)
		pushEvent(10, ai.ToolCallStart("call-patch", "apply_config_patch"), stepDelay)
		pushEvent(11, ai.ToolCallDelta("call-patch", `{"service":"checkout-api","max_conns":640,`), 0)
		pushEvent(12, ai.ToolCallDelta("call-patch", `"strategy":"rolling"}`), stepDelay)
		pushEvent(13, ai.ToolCallDone("call-patch", json.RawMessage(`{"service":"checkout-api","max_conns":640,"strategy":"rolling"}`)), 0)
		pushEvent(14, ai.RunFinish(ai.FinishToolCalls, ai.Usage{InputTokens: 48, OutputTokens: 54, ReasoningTokens: 18, TotalTokens: 102}), 0)
		chunks = append(chunks, sseScriptChunk{raw: []byte("data: [DONE]\n\n")})
		return chunks

	case 2: // Stop, Edit & Regenerate
		promptText := lastMsg.Text()
		pushEvent(1, ai.RunStart(req.RunID, ""), 0)
		pushEvent(2, ai.TextStart(""), 0)
		if strings.Contains(strings.ToLower(promptText), "2-bullet") || strings.Contains(strings.ToLower(promptText), "executive") {
			concise := []string{
				"• Root cause: deploy v2.14 raised worker concurrency to 16 without scaling PgBouncer (400 cap). ",
				"• Fix: capped per-pod pool at 10 and raised PgBouncer max_conns to 520 via canary rollout.",
			}
			for i, tok := range concise {
				pushEvent(3+i, ai.TextDelta(tok), stepDelay)
			}
			pushEvent(6, ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 32, OutputTokens: 44, TotalTokens: 76}), 0)
			chunks = append(chunks, sseScriptChunk{raw: []byte("data: [DONE]\n\n")})
			return chunks
		}
		pace := 34 * time.Millisecond
		if burst {
			pace = 4 * time.Millisecond
		}
		timeline := []string{
			"1. 14:02 UTC — Deploy v2.14 rolled out across 38 checkout-api pods. ",
			"2. 14:05 UTC — PgBouncer client queue exceeded 400 connections. ",
			"3. 14:07 UTC — Pager alerted on p99 latency crossing 180 ms threshold. ",
			"4. 14:11 UTC — On-call isolated saturation to eu-central pooler tier. ",
			"5. 14:15 UTC — Canary patch raised max_conns to 520 with circuit breaker. ",
			"6. 14:19 UTC — Tail latency normalized at 19 ms; incident closed.",
		}
		seq := 3
		for _, line := range timeline {
			words := strings.SplitAfter(line, " ")
			for _, w := range words {
				if w == "" {
					continue
				}
				d := pace
				if seq == 3 {
					d = 0
				}
				pushEvent(seq, ai.TextDelta(w), d)
				seq++
			}
		}
		pushEvent(seq, ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 40, OutputTokens: 96, TotalTokens: 136}), 0)
		chunks = append(chunks, sseScriptChunk{raw: []byte("data: [DONE]\n\n")})
		return chunks

	case 3: // Truncated Stream
		pushEvent(1, ai.RunStart(req.RunID, ""), 0)
		pushEvent(2, ai.TextStart(""), 0)
		pushEvent(3, ai.TextDelta("Region eu-central: 4 ms replication lag. "), 0)
		pushEvent(4, ai.TextDelta("Region us-east: 11 ms replication lag. "), stepDelay)
		pushEvent(5, ai.TextDelta("Region us-west: 7 ms replication lag. "), stepDelay)
		if truncate {
			// Deliberately unterminated SSE frame at EOF -> ReadSSE yields ErrStreamTruncated!
			chunks = append(chunks, sseScriptChunk{
				raw:   []byte(`data: {"kind":"text_delta","delta":"Region ap-northeast: 19`),
				delay: stepDelay,
			})
			return chunks
		}
		pushEvent(6, ai.TextDelta("Region ap-northeast: 19 ms replication lag. All replicas healthy."), stepDelay)
		pushEvent(7, ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 28, OutputTokens: 46, TotalTokens: 74}), 0)
		chunks = append(chunks, sseScriptChunk{raw: []byte("data: [DONE]\n\n")})
		return chunks

	default: // Scenario 0: Streaming & Reasoning (or custom user prompt)
		userPrompt := strings.TrimSpace(lastMsg.Text())
		pushEvent(1, ai.RunStart(req.RunID, ""), 0)
		reasonTokens := []string{
			"Inspecting PgBouncer pool telemetry for ",
			"checkout-api... ",
			"38 pods × 16 workers = 608 demand against max_conns=400. ",
			"Queueing knee occurs at 82% pool utilization.",
		}
		seq := 2
		for i, rt := range reasonTokens {
			d := stepDelay
			if i == 0 {
				d = 0
			}
			pushEvent(seq, ai.ReasoningDelta(rt), d)
			seq++
		}
		pushEvent(seq, ai.ReasoningDone("sig-stream-0", false), 0)
		seq++
		pushEvent(seq, ai.TextStart(""), 0)
		seq++

		body := "Root cause: worker pool demand (608) exceeds PgBouncer capacity (400) in eu-central. Cap per-pod pool size to 10 connections and raise max_conns to 520 via canary rollout."
		if userPrompt != "" && userPrompt != aiScenarios[0].prompt {
			body = "Analyzed \"" + userPrompt + "\": pool demand (608) exceeds PgBouncer capacity (400). Cap per-pod pool size to 10 connections and roll out max_conns=520."
		}
		words := strings.SplitAfter(body, " ")
		for i, w := range words {
			if w == "" {
				continue
			}
			d := stepDelay
			if burst && i%5 != 0 {
				// Coalesce 5 SSE frames per micro-burst so Raw Chunks visibly outpaces UI Flushes!
				d = 0
			}
			pushEvent(seq, ai.TextDelta(w), d)
			seq++
		}
		pushEvent(seq, ai.RunFinish(ai.FinishStop, ai.Usage{InputTokens: 54, OutputTokens: 112, ReasoningTokens: 34, TotalTokens: 166}), 0)
		chunks = append(chunks, sseScriptChunk{raw: []byte("data: [DONE]\n\n")})
		return chunks
	}
}

func renderAIPlayground(_ *SiteState) {
	window := ui.Current()
	tokens := kit.CurrentTokens()

	var closed atomic.Bool
	ui.OnCleanup(func() { closed.Store(true) })

	postUI := func(fn func()) {
		if closed.Load() {
			return
		}
		window.Post(func() {
			if !closed.Load() {
				fn()
			}
		})
	}

	scenarioIdx := ui.NewSignal(0)
	speedIdx := ui.NewSignal(0) // 0 = Normal, 1 = Burst 500 tok/s
	promptInput := ui.NewSignal("")

	var activeScenario atomic.Int32
	var burstFlag atomic.Bool
	var truncateArmed atomic.Bool

	ui.Watch(scenarioIdx.Get, func(idx, _ int) {
		activeScenario.Store(int32(idx))
	})
	ui.Watch(speedIdx.Get, func(idx, _ int) {
		burstFlag.Store(idx == 1)
	})

	var rawChunksAtomic atomic.Int64
	var flushPending atomic.Bool
	rawChunksSig := ui.NewSignal[int64](0)
	uiFlushesSig := ui.NewSignal[int64](0)
	var rowMounts atomic.Int64
	var mountSyncPending atomic.Bool
	rowMountsSig := ui.NewSignal[int64](0)

	noteRowMounted := func() {
		rowMounts.Add(1)
		if mountSyncPending.CompareAndSwap(false, true) {
			postUI(func() {
				mountSyncPending.Store(false)
				rowMountsSig.Set(rowMounts.Load())
			})
		}
	}

	logs := newLogBuffer("Mounted Two-Lane Session (2 seed rows, 0 active slots)")

	recordChunkFlush := func() {
		rawChunksAtomic.Add(1)
		if flushPending.CompareAndSwap(false, true) {
			postUI(func() {
				flushPending.Store(false)
				rawChunksSig.Set(rawChunksAtomic.Load())
				uiFlushesSig.Set(uiFlushesSig.Peek() + 1)
			})
		}
	}

	metricsTool := ai.DefineTool(ai.ToolSpec[aiMetricsInput, aiMetricsOutput]{
		Approval: ai.AutoApprove,
		Execute: func(ctx context.Context, in aiMetricsInput) (aiMetricsOutput, error) {
			timer := time.NewTimer(18 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return aiMetricsOutput{}, ctx.Err()
			case <-timer.C:
			}
			svc := in.Service
			if svc == "" {
				svc = "checkout-api"
			}
			postUI(func() {
				logs.Add(fmt.Sprintf("Auto-executed query_metrics(%s) -> 398/400 conns", svc))
			})
			return aiMetricsOutput{
				Service:     svc,
				P99Ms:       184,
				ActiveConns: 398,
				PoolLimit:   400,
			}, nil
		},
	})

	patchTool := ai.DefineTool(ai.ToolSpec[aiPatchInput, aiPatchOutput]{
		Approval: ai.RequireApproval,
		Execute: func(ctx context.Context, in aiPatchInput) (aiPatchOutput, error) {
			timer := time.NewTimer(18 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return aiPatchOutput{}, ctx.Err()
			case <-timer.C:
			}
			postUI(func() {
				logs.Add(fmt.Sprintf("Executed approved apply_config_patch(%s, max=%d, %s)", in.Service, in.MaxConns, in.Strategy))
			})
			return aiPatchOutput{
				Service:  in.Service,
				MaxConns: in.MaxConns,
				Strategy: in.Strategy,
				Applied:  true,
			}, nil
		},
	})

	tools := []ai.Tool{metricsTool, patchTool}

	transport := ai.TransportFunc(func(ctx context.Context, req ai.Request) iter.Seq2[ai.Event, error] {
		scen := int(activeScenario.Load())
		burst := burstFlag.Load()
		trunc := scen == 3 && truncateArmed.Swap(false)
		script := buildScenarioSSEChunks(req, scen, burst, trunc)
		reader := &ssePacedReader{ctx: ctx, chunks: script}

		return func(yield func(ai.Event, error) bool) {
			for ev, err := range ai.DecodeSSEEvents(ai.ReadSSE(ctx, reader)) {
				if err != nil {
					yield(ai.Event{}, err)
					return
				}
				recordChunkFlush()
				if !yield(ev, nil) {
					return
				}
			}
		}
	})

	initialSnap := buildInitialAISnapshot()
	branches := history.WithClone(ai.Snapshot.Clone).
		WithEqual(ai.Snapshot.Equal).
		NewStack(initialSnap, history.WithLimit(24))
	branchRevSig := ui.NewSignal(1)

	var activeSess *ui.Signal[*ai.Session]
	var newBoundSession func(seed *ai.Snapshot) *ai.Session

	pushCheckpoint := func(sess *ai.Session, label string) {
		if closed.Load() || activeSess == nil || sess != activeSess.Peek() {
			return
		}
		if branches.Push(sess.Snapshot(), history.WithLabel(label)) {
			branchRevSig.Set(branches.PeekMeta().Index + 1)
		}
	}

	newBoundSession = func(seed *ai.Snapshot) *ai.Session {
		var sess *ai.Session
		sess = ai.NewSession(transport, ai.SessionOptions{
			ThreadID:        "incident-402",
			Model:           "hydrogen-4",
			Tools:           tools,
			InitialSnapshot: seed,
			Clock:           ai.ContextClock(window),
			OnFinish: func(msg ai.Message) {
				postUI(func() {
					pushCheckpoint(sess, "Turn "+msg.ID)
					logs.Add(fmt.Sprintf("Committed %s (%d tok) · Row mounts=%d", msg.ID, msg.Usage.TotalTokens, rowMounts.Load()))
				})
			},
			OnError: func(err error) {
				postUI(func() {
					logs.Add("Stream error: " + err.Error())
				})
			},
		})
		return sess
	}

	activeSess = ui.NewSignal(newBoundSession(&initialSnap))
	ui.OnCleanup(func() {
		if s := activeSess.Peek(); s != nil {
			s.Close()
		}
	})

	replaceSessionWithSnapshot := func(snap ai.Snapshot, logMsg string) {
		prev := activeSess.Peek()
		rowMounts.Store(0)
		rowMountsSig.Set(0)
		next := newBoundSession(&snap)
		activeSess.Set(next)
		if prev != nil {
			prev.Close()
		}
		branchRevSig.Set(branches.PeekMeta().Index + 1)
		logs.Add(logMsg)
	}

	ui.DynamicOn(activeSess.Get, func(sess *ai.Session) {
		chat := ai.UseSession(sess)

		lastUserMessageID := func() (string, bool) {
			refs := chat.CommittedRefs().Get()
			for i := len(refs) - 1; i >= 0; i-- {
				if refs[i].Role == ai.RoleUser {
					return refs[i].ID, true
				}
			}
			return "", false
		}

		peekLastUserMessageID := func() (string, bool) {
			refs := chat.CommittedRefs().Peek()
			for i := len(refs) - 1; i >= 0; i-- {
				if refs[i].Role == ai.RoleUser {
					return refs[i].ID, true
				}
			}
			return "", false
		}

		canMutateHistory := func() bool {
			if !chat.Status().CanSend() {
				return false
			}
			_, ok := lastUserMessageID()
			return ok
		}

		runCurrentScenario := func() {
			if !chat.PeekStatus().CanSend() {
				return
			}
			idx := scenarioIdx.Peek()
			activeScenario.Store(int32(idx))
			truncateArmed.Store(idx == 3)
			spec := aiScenarios[idx]
			mountsBefore := rowMounts.Load()
			if err := chat.Send(spec.prompt); err == nil {
				logs.Add(fmt.Sprintf("Started %q (mounts %d -> %d for user prompt)", spec.label, mountsBefore, mountsBefore+1))
			}
		}

		sendCustomPrompt := func() {
			if !chat.PeekStatus().CanSend() {
				return
			}
			txt := strings.TrimSpace(promptInput.Peek())
			if txt == "" {
				runCurrentScenario()
				return
			}
			activeScenario.Store(0)
			truncateArmed.Store(false)
			promptInput.Set("")
			if err := chat.Send(txt); err == nil {
				logs.Add("Sent custom prompt")
			}
		}

		retryTruncatedOrLast := func() {
			truncateArmed.Store(false)
			if err := chat.Reload(); err == nil {
				logs.Add("Retrying last user turn over healthy SSE stream")
			}
		}

		playgroundSplit(
			func() {
				playgroundStage("Streaming Agent & Tool Approval Workbench", "Two-lane 120fps rendering over pure io.Reader SSE framing", func() {
					kit.SegmentedControl(speedIdx, kit.Choices{
						Label: "Stream speed",
						Items: []kit.Choice{
							{Label: "Normal"},
							{Label: "Burst 500 tok/s"},
						},
					})
				}, func() {
					var tabChoices []kit.Choice
					for _, sc := range aiScenarios {
						tabChoices = append(tabChoices, kit.Choice{Label: sc.label})
					}
					kit.Tabs(scenarioIdx, kit.Choices{
						Label: "AI scenarios",
						Items: tabChoices,
						Style: []s.Attr{s.Wrap(true), s.MaxWidth(s.Fill)},
					})

					summaryText := func() string { return aiScenarios[scenarioIdx.Get()].summary }
					ui.Text(summaryText).
						BaseStyle(s.FontSize(12), s.LineHeight(1.4), s.MinWidth(0)).
						Style(
							s.When(func() bool { return !isPhone() }, s.SingleLine(true)),
							s.TextColor(func() s.Color { return tokens().TextSecondary }),
						).
						Tooltip(summaryText)

					// Fixed-height 288px transcript scroll well (FollowEnd keeps streaming tail visible with 0 layout shift).
					kit.ScrollArea(kit.ScrollAreaOptions{
						Label:         "Conversation transcript",
						Orientation:   kit.ScrollVertical,
						FollowEnd:     true,
						FadeEdges:     true,
						FadeSize:      14,
						FadeColorFunc: func() s.Color { return tokens().SurfaceMuted },
						Style: []s.Attr{
							s.Width(s.Fill), s.Height(288), s.NoShrink(true), s.Radius(12), s.BorderWidth(1),
							s.Dynamic(func() s.Attr {
								t := tokens()
								return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
							}),
						},
					}, func() {
						ui.Column().BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Padding(12), s.Gap(10)).Children(func() {
							empty := func() bool {
								return len(chat.CommittedRefs().Get()) == 0 && !chat.HasActive()
							}
							ui.Show(empty, func() {
								ui.Column().BaseStyle(s.Width(s.Fill), s.Height(258), s.Align(s.Center), s.Justify(s.Center), s.Gap(6)).Children(func() {
									ui.Text("Thread cleared").BaseStyle(s.FontSize(13), s.FontWeight(kit.TypeScale.LabelWeight)).
										Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
									ui.Text("Click Run Scenario or type a prompt below to start streaming.").BaseStyle(s.FontSize(12)).
										Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
								})
							})

							// LANE 1: Committed transcript — comparable MessageRef keys, 0 updates while tokens stream!
							ui.For(chat.CommittedRefs().Get, ai.MessageRef.Key, func(ref ai.MessageRef) {
								noteRowMounted()
								msg, ok := chat.Message(ref.ID)
								if !ok {
									return
								}
								renderCommittedMessageRow(msg, tokens)
							})

							// LANE 2: Active streaming turn — frame-coalesced PartSlot leaf updates + inline approval gate!
							ui.Show(chat.HasActive, func() {
								renderActiveTurnCard(chat, logs, tokens)
							})
						})
					})

					// Fixed-height status & recovery banner (zero vertical jitter).
					statusBanner(38, func() kit.NoticeTone {
						switch chat.Status().Phase {
						case ai.PhaseFailed:
							return kit.ErrorTone
						case ai.PhaseAwaitingApproval, ai.PhaseStopped:
							return kit.WarningTone
						case ai.PhaseConnecting, ai.PhaseStreaming, ai.PhaseExecutingTools:
							return kit.InfoTone
						default:
							return kit.SuccessTone
						}
					}, func() string {
						st := chat.Status()
						switch st.Phase {
						case ai.PhaseConnecting:
							return fmt.Sprintf("Connecting SSE stream (Step %d)…", st.Step)
						case ai.PhaseStreaming:
							return fmt.Sprintf("Streaming at 120fps (Step %d) · Committed row mounts frozen at %d", st.Step, rowMountsSig.Get())
						case ai.PhaseAwaitingApproval:
							return fmt.Sprintf("Paused for human tool approval (%d pending)", len(chat.PendingApprovals().Get()))
						case ai.PhaseExecutingTools:
							return fmt.Sprintf("Executing approved client tools (Step %d)…", st.Step)
						case ai.PhaseStopped:
							return "Stream stopped · Partial turn committed to history"
						case ai.PhaseFailed:
							return fmt.Sprintf("%s error: %s", st.Kind, st.Msg)
						default:
							return fmt.Sprintf("Ready · %d committed messages · %d row mounts", len(chat.CommittedRefs().Get()), rowMountsSig.Get())
						}
					}, func() {
						ui.Show(func() bool { return chat.Status().Phase == ai.PhaseFailed }, func() {
							kit.Button("Retry", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).
								OnClick(retryTruncatedOrLast)
						})
					})

					// Custom prompt composer row.
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Gap(8), s.Align(s.Center), s.MinWidth(0)).Children(func() {
						kit.TextInput(promptInput, kit.InputOptions{
							Label:       "Custom prompt",
							Placeholder: "Ask a follow-up question or click Run Scenario…",
							Style:       []s.Attr{s.Grow(1), s.MinWidth(0)},
						})
						kit.Button("Send", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							Disabled(func() bool { return !chat.Status().CanSend() }).
							OnClick(sendCustomPrompt)
					})

					// Action controls bar (pure idiomatic English labels — zero Go symbols).
					btnCompact := s.Padding(0, 10)
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Wrap(true), s.Gap(5), s.Align(s.Center)).Children(func() {
						kit.Button("Run Scenario", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).
							Style(btnCompact).
							Disabled(func() bool { return !chat.Status().CanSend() }).
							OnClick(runCurrentScenario)

						kit.Button("Stop", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							Style(btnCompact).
							Disabled(func() bool { return !chat.Status().CanStop() }).
							OnClick(func() {
								chat.Stop()
								pushCheckpoint(sess, "Stopped stream")
								logs.Add("Aborted active stream; partial turn committed")
							})

						kit.Button("Edit Last", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							Style(btnCompact).
							Disabled(func() bool { return !canMutateHistory() }).
							OnClick(func() {
								id, ok := peekLastUserMessageID()
								if !ok {
									return
								}
								activeScenario.Store(2)
								truncateArmed.Store(false)
								if err := chat.EditText(id, "Draft a concise 2-bullet executive summary for incident #402."); err == nil {
									logs.Add("Edited " + id + " (Rev +1) and truncated later turns")
								}
							})

						kit.Button("Regenerate", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
							Style(btnCompact).
							Disabled(func() bool { return !canMutateHistory() }).
							OnClick(func() {
								truncateArmed.Store(false)
								if err := chat.Reload(); err == nil {
									logs.Add("Regenerating last assistant turn")
								}
							})

						kit.Button("Undo", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
							Style(btnCompact).
							Disabled(func() bool { return !chat.Status().CanSend() || !branches.CanUndo() }).
							OnClick(func() {
								if branches.Undo() {
									replaceSessionWithSnapshot(branches.Peek(), fmt.Sprintf("Undo -> restored checkpoint Rev %d", branches.PeekMeta().Index+1))
								}
							})

						kit.Button("Redo", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
							Style(btnCompact).
							Disabled(func() bool { return !chat.Status().CanSend() || !branches.CanRedo() }).
							OnClick(func() {
								if branches.Redo() {
									replaceSessionWithSnapshot(branches.Peek(), fmt.Sprintf("Redo -> restored checkpoint Rev %d", branches.PeekMeta().Index+1))
								}
							})

						kit.Button("Clear", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
							Style(btnCompact).
							OnClick(func() {
								rowMounts.Store(0)
								rowMountsSig.Set(0)
								chat.Clear()
								pushCheckpoint(sess, "Cleared thread")
								logs.Add("Cleared transcript history")
							})
					})
				})
			},
			func() {
				inspectorPanel("Runtime Inspector", "Two-lane reactive metrics & SSE telemetry", func() {
					ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(8), s.Width(s.Fill)).Children(func() {
						metricTileTone("Phase", func() string {
							return displayChatPhase(chat.Status().Phase)
						}, func() kit.BadgeTone {
							switch chat.Status().Phase {
							case ai.PhaseFailed:
								return kit.BadgeDanger
							case ai.PhaseAwaitingApproval:
								return kit.BadgeWarning
							case ai.PhaseConnecting, ai.PhaseStreaming, ai.PhaseExecutingTools:
								return kit.BadgeInfo
							default:
								return kit.BadgeNeutral
							}
						})
						metricTile("Loop Step", func() string {
							st := chat.Status()
							if st.Step == 0 {
								return "Idle"
							}
							return fmt.Sprintf("Step %d", st.Step)
						})
						metricTile("Committed / Slots", func() string {
							return fmt.Sprintf("%d / %d", len(chat.CommittedRefs().Get()), len(chat.ActiveSlots().Get()))
						})
						metricTileTone("Row Mounts", func() string {
							return fmt.Sprintf("%d", rowMountsSig.Get())
						}, func() kit.BadgeTone { return kit.BadgeSuccess })
						metricTile("Chunks / Flushes", func() string {
							return fmt.Sprintf("%d / %d", rawChunksSig.Get(), uiFlushesSig.Get())
						})
						metricTile("Total Tokens", func() string {
							return fmt.Sprintf("%d", chat.Usage().TotalTokens)
						})
						metricTileTone("Approvals", func() string {
							n := len(chat.PendingApprovals().Get())
							return fmt.Sprintf("%d pending", n)
						}, func() kit.BadgeTone {
							if len(chat.PendingApprovals().Get()) > 0 {
								return kit.BadgeWarning
							}
							return kit.BadgeNeutral
						})
						metricTile("Checkpoints", func() string {
							return fmt.Sprintf("Rev %d", branchRevSig.Get())
						})
					})
				}, logs)
			},
		)
	})
}

func renderCommittedMessageRow(msg ai.Message, tokens func() kit.Tokens) {
	isUser := msg.Role == ai.RoleUser
	ui.Column().
		BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Padding(10, 12), s.Gap(6), s.Radius(10), s.BorderWidth(1)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			if isUser {
				return s.Of(s.Background(t.AccentSubtle), s.BorderColor(t.AccentBorder))
			}
			return s.Of(s.Background(t.Surface), s.BorderColor(t.BorderSubtle))
		})).
		Children(func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.MinWidth(0)).Children(func() {
				roleLabel := "Assistant"
				if isUser {
					roleLabel = "Operator"
				}
				ui.Text(roleLabel).BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.HeadingWeight)).
					Style(s.TextColor(func() s.Color {
						if isUser {
							return tokens().AccentStrong
						}
						return tokens().Foreground
					}))
				ui.Text(fmt.Sprintf("%s · v%d", msg.ID, msg.Rev)).
					BaseStyle(s.FontSize(11), s.Font("monospace"), s.FontFeatures("tnum")).
					Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
				if msg.StopReason == ai.StopAborted {
					kit.BadgeWith("Aborted", kit.BadgeOptions{Tone: kit.BadgeWarning, Size: kit.Small, Pill: true})
				} else if msg.StopReason == ai.StopFailed {
					kit.BadgeWith("Truncated", kit.BadgeOptions{Tone: kit.BadgeDanger, Size: kit.Small, Pill: true})
				}
				if msg.Usage.TotalTokens > 0 {
					ui.Spacer()
					ui.Text(fmt.Sprintf("%d tok", msg.Usage.TotalTokens)).
						BaseStyle(s.FontSize(11), s.FontFeatures("tnum")).
						Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
				}
			})

			for _, part := range msg.Parts {
				p := part
				switch p.Kind {
				case ai.PartReasoning:
					if strings.TrimSpace(p.Text) != "" {
						renderReasoningBox(func() string { return p.Text }, tokens)
					}
				case ai.PartText:
					if p.Text != "" {
						ui.Text(p.Text).BaseStyle(s.FontSize(13), s.LineHeight(1.45), s.Width(s.Fill), s.MinWidth(0)).
							Style(s.TextColor(func() s.Color { return tokens().Foreground }))
					}
				case ai.PartToolCall:
					renderCommittedToolCallChip(p, tokens)
				}
			}
		})
}

func renderActiveTurnCard(chat *ai.ChatView, logs *logBuffer, tokens func() kit.Tokens) {
	ui.Column().
		BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Padding(10, 12), s.Gap(8), s.Radius(10), s.BorderWidth(1)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			return s.Of(s.Background(t.Surface), s.BorderColor(t.AccentBorder))
		})).
		Children(func() {
			ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true)).Children(func() {
				ui.Icon(lucide.Sparkles()).BaseStyle(s.Size(13), s.NoShrink(true)).
					Style(s.TextColor(func() s.Color { return tokens().Accent })).AccessHidden(true)
				ui.Text("Assistant · Active Lane").BaseStyle(s.FontSize(11), s.FontWeight(kit.TypeScale.HeadingWeight)).
					Style(s.TextColor(func() s.Color { return tokens().AccentStrong }))
				kit.BadgeWith(func() string { return displayChatPhase(chat.Status().Phase) }, kit.BadgeOptions{
					Tone: kit.BadgeInfo,
					Size: kit.Small,
					Pill: true,
				})
			})

			ui.For(chat.ActiveSlots().Get, ai.PartSlot.Key, func(slot ai.PartSlot) {
				switch slot.Kind {
				case ai.PartReasoning:
					txt := chat.SlotText(slot.Index)
					renderReasoningBox(txt.Get, tokens)
				case ai.PartText:
					txt := chat.SlotText(slot.Index)
					ui.Text(txt.Get).BaseStyle(s.FontSize(13), s.LineHeight(1.45), s.Width(s.Fill), s.MinWidth(0)).
						Style(s.TextColor(func() s.Color { return tokens().Foreground }))
				case ai.PartToolCall:
					tv := chat.SlotTool(slot.Index)
					renderActiveToolSlot(tv, tokens)
				}
			})

			// Inline Human-in-the-Loop Tool Approval Gate.
			ui.For(chat.PendingApprovals().Get, func(a ai.ApprovalRequest) string { return a.CallID }, func(req ai.ApprovalRequest) {
				ui.Column().
					BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Padding(10), s.Gap(8), s.Radius(8), s.BorderWidth(1)).
					Style(s.Dynamic(func() s.Attr {
						t := tokens()
						return s.Of(s.Background(t.Warning.Alpha(.08)), s.BorderColor(t.Warning.Alpha(.32)))
					})).
					Children(func() {
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.MinWidth(0)).Children(func() {
							kit.BadgeWith("Approval Required", kit.BadgeOptions{Tone: kit.BadgeWarning, Size: kit.Small, Pill: true})
							ui.Text(req.ToolName).BaseStyle(s.Font("monospace"), s.FontSize(12), s.FontWeight(s.Semibold), s.MinWidth(0)).
								Style(s.TextColor(func() s.Color { return tokens().Foreground }))
						})
						ui.Text(string(req.Args)).
							BaseStyle(s.Font("monospace"), s.FontSize(11), s.LineHeight(1.35), s.Width(s.Fill), s.MinWidth(0)).
							Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
						ui.Row().BaseStyle(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(6), s.Width(s.Fill)).Children(func() {
							kit.Button("Approve", kit.ButtonOptions{Variant: kit.Primary, Size: kit.Small}).
								OnClick(func() {
									if err := chat.ApproveTool(req.CallID); err == nil {
										logs.Add("Approved " + req.ToolName + " with original arguments")
									}
								})
							kit.Button("Edit Args & Approve", kit.ButtonOptions{Variant: kit.Secondary, Size: kit.Small}).
								OnClick(func() {
									edited := json.RawMessage(`{"service":"checkout-api","max_conns":520,"strategy":"canary"}`)
									if err := chat.ApproveToolWithArgs(req.CallID, edited); err == nil {
										logs.Add("Approved " + req.ToolName + " with edited canary args (max_conns=520)")
									}
								})
							kit.Button("Deny", kit.ButtonOptions{Variant: kit.Ghost, Size: kit.Small}).
								OnClick(func() {
									if err := chat.DenyTool(req.CallID, "Freeze window active; manual DBA sign-off required"); err == nil {
										logs.Add("Denied " + req.ToolName + " -> emitted synthetic error result")
									}
								})
						})
					})
			})
		})
}

func renderReasoningBox(textFn func() string, tokens func() kit.Tokens) {
	ui.Column().
		BaseStyle(s.Width(s.Fill), s.MinWidth(0), s.Padding(7, 10), s.Radius(8), s.BorderWidth(1)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
		})).
		Children(func() {
			ui.Text(textFn).BaseStyle(s.FontSize(12), s.LineHeight(1.4), s.Width(s.Fill), s.MinWidth(0)).
				Style(s.TextColor(func() s.Color { return tokens().TextSecondary }))
		})
}

func renderCommittedToolCallChip(p ai.Part, tokens func() kit.Tokens) {
	tone := kit.BadgeSuccess
	statusLabel := p.Outcome.String()
	if p.Outcome == ai.OutcomeDenied {
		tone = kit.BadgeWarning
	} else if p.ToolState == ai.ToolFailed {
		tone = kit.BadgeDanger
	}
	ui.Row().
		BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.Padding(5, 8), s.Radius(8), s.BorderWidth(1)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
		})).
		Children(func() {
			kit.BadgeWith(statusLabel, kit.BadgeOptions{Tone: tone, Size: kit.Small, Pill: true})
			ui.Text(p.ToolName).BaseStyle(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold)).
				Style(s.TextColor(func() s.Color { return tokens().Foreground }))
			if len(p.Args) > 0 {
				ui.Text(string(p.Args)).BaseStyle(s.Font("monospace"), s.FontSize(11), s.MinWidth(0), s.Grow(1), s.SingleLine(true)).
					Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
			}
		})
}

func renderActiveToolSlot(tv ui.Reader[ai.ToolCallView], tokens func() kit.Tokens) {
	ui.Row().
		BaseStyle(s.Direction(s.Horizontal), s.Width(s.Fill), s.MinWidth(0), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.Padding(5, 8), s.Radius(8), s.BorderWidth(1)).
		Style(s.Dynamic(func() s.Attr {
			t := tokens()
			return s.Of(s.Background(t.SurfaceMuted), s.BorderColor(t.BorderSubtle))
		})).
		Children(func() {
			kit.BadgeWith(func() string { return tv.Get().State.String() }, kit.BadgeOptions{
				Tone: kit.BadgeInfo,
				Size: kit.Small,
				Pill: true,
			})
			ui.Text(func() string { return tv.Get().ToolName }).
				BaseStyle(s.Font("monospace"), s.FontSize(11), s.FontWeight(s.Semibold)).
				Style(s.TextColor(func() s.Color { return tokens().Foreground }))
			ui.Text(func() string { return tv.Get().RawArgs }).
				BaseStyle(s.Font("monospace"), s.FontSize(11), s.MinWidth(0), s.Grow(1), s.SingleLine(true)).
				Style(s.TextColor(func() s.Color { return tokens().TextMuted }))
		})
}
