package oracle

import (
	"fmt"
	"slices"
	"strings"
)

const maxShrinkProbes = 500

type failureKind uint8

const (
	failureNone failureKind = iota
	failureViolation
	failurePanic
	failureBubbleDeadlock
	failureUndeclaredState
)

var failureNames = [...]string{"none", "violation", "panic", "synctest-deadlock-or-leak", "undeclared-reach-state"}

// Fingerprint locks shrinking onto the exact initial failure mode (ORC-010),
// omitting Step so deleting earlier irrelevant operations keeps the match valid.
type Fingerprint struct {
	Kind       failureKind
	LawID      string
	Checkpoint string
}

type evalResult[Obs any] struct {
	fp      Fingerprint
	verdict Verdict
	trace   []Record[Obs]
	reached []string
}

func (r evalResult[Obs]) failed() bool { return r.fp.Kind != failureNone }

func shrinkOps[Op, Obs any](
	initial []Op,
	initialRes evalResult[Obs],
	shrinkOp func(Op) []Op,
	eval func([]Op) evalResult[Obs],
) (reduced []Op, reducedRes evalResult[Obs], probes int) {
	target, cur, curRes := initialRes.fp, slices.Clone(initial), initialRes
	try := func(cand []Op) bool {
		if probes >= maxShrinkProbes {
			return false
		}
		probes++
		if res := eval(cand); res.fp == target {
			cur, curRes = slices.Clone(cand), res
			return true
		}
		return false
	}

	if initialRes.fp.Kind == failureViolation && initialRes.verdict.Step >= 0 && initialRes.verdict.Step+1 < len(cur) {
		_ = try(cur[:initialRes.verdict.Step+1])
	}

	for chunks := 2; len(cur) > 0 && chunks <= len(cur) && probes < maxShrinkProbes; {
		n, hit := len(cur), false
		for c := chunks - 1; c >= 0 && probes < maxShrinkProbes; c-- {
			start, end := (c*n)/chunks, ((c+1)*n)/chunks
			if end > start && try(slices.Concat(cur[:start], cur[end:])) {
				chunks = max(2, chunks-1)
				hit = true
				break
			}
		}
		if !hit {
			if chunks == len(cur) {
				break
			}
			chunks = min(len(cur), chunks*2)
		}
	}

	if shrinkOp != nil {
		for i := 0; i < len(cur) && probes < maxShrinkProbes; i++ {
			for advanced := true; advanced && probes < maxShrinkProbes; {
				advanced = false
				for _, simpler := range shrinkOp(cur[i]) {
					cand := slices.Clone(cur)
					cand[i] = simpler
					if try(cand) {
						advanced = true
						break
					}
				}
			}
		}
	}
	return cur, curRes, probes
}

func formatFailureReport[Op, Obs, Expected any](
	prop *Property[Op, Obs, Expected],
	origin string,
	origLen int,
	reduced []Op,
	res evalResult[Obs],
	probes int,
) string {
	var b strings.Builder
	fmt.Fprintf(&b, "\n=== ORACLE FAILURE [%s]: %s ===\nOrigin:     %s\nLaw:        %s\nAuthority:  %s\n",
		failureNames[res.fp.Kind], res.fp.LawID, origin, prop.Law.Statement, prop.Law.Authority)
	if prop.Law.Limits != "" {
		fmt.Fprintf(&b, "Limits:     %s\n", prop.Law.Limits)
	}
	fmt.Fprintf(&b, "Checkpoint: %s (step %d, shrunk %d -> %d ops in %d probes)\nMessage:    %s\n\nMinimal Go Reproducer (paste into Fixed):\n  {\n      Name: %q,\n",
		res.fp.Checkpoint, res.verdict.Step, origLen, len(reduced), probes, res.verdict.Message, "repro_"+res.fp.LawID)
	if len(reduced) == 0 {
		b.WriteString("      Ops:  nil,\n  }\n")
		return b.String()
	}
	sliceType := fmt.Sprintf("%T", reduced)
	if dot := strings.LastIndexByte(sliceType, '.'); dot >= 0 && strings.HasPrefix(sliceType, "[]") {
		sliceType = "[]" + sliceType[dot+1:]
	}
	fmt.Fprintf(&b, "      Ops: %s{\n", sliceType)
	for _, op := range reduced {
		text := fmt.Sprint(op)
		if prop.FormatOp != nil {
			text = prop.FormatOp(op)
		}
		fmt.Fprintf(&b, "          %s,\n", text)
	}
	b.WriteString("      },\n  }\n")
	return b.String()
}
