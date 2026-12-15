package action

import "github.com/egoist/mygo/ui"

// PromptChoice describes one selectable parameter value.
type PromptChoice struct {
	Value, Label, Detail, Keywords string
	Disabled                       bool
}

// ParamSpec requests free text or, with Choices, a selection. Validate returns
// an error message for invalid input and an empty string for valid input.
type ParamSpec struct {
	Placeholder string
	Choices     func() []PromptChoice
	Validate    func(input string) string
}

// PromptPhase identifies whether a parameter is requested.
type PromptPhase uint8

const (
	PromptIdle PromptPhase = iota
	PromptActive
)

// PromptState holds the pending invocation. Choices is nil for free text.
type PromptState struct {
	Phase                    PromptPhase
	ActionID                 ID
	ActionLabel, Placeholder string
	Choices                  []PromptChoice
	Error                    string
	Via                      InvokeSource
}

// Invoke starts a prompt or executes an available action immediately.
func (r *Registry) Invoke(id ID, source InvokeSource) bool {
	s := r.byID[id]
	if !r.available(s) {
		return false
	}
	if s.Params == nil {
		r.run(s, "", source)
		return true
	}
	p := PromptState{Phase: PromptActive, ActionID: id, ActionLabel: s.Label, Via: source, Placeholder: s.Params.Placeholder}
	if s.Params.Choices != nil {
		p.Choices = append([]PromptChoice{}, s.Params.Choices()...)
	}
	r.prompt.Set(p)
	return true
}

// InvokeWithParam supplies a parameter directly, subject to the prompt's rules.
func (r *Registry) InvokeWithParam(id ID, param string, source InvokeSource) bool {
	s := r.byID[id]
	if !r.available(s) || s.Params.validate(param) != "" {
		return false
	}
	r.run(s, param, source)
	return true
}

func (p *ParamSpec) validate(value string) string {
	if p == nil {
		return ""
	}
	if p.Choices != nil {
		valid := false
		for _, c := range p.Choices() {
			if c.Value == value && !c.Disabled {
				valid = true
				break
			}
		}
		if !valid {
			return "Choose an available option"
		}
	}
	if p.Validate != nil {
		return p.Validate(value)
	}
	return ""
}

func (r *Registry) run(s *Spec, param string, via InvokeSource) {
	c := ExecContext{ID: s.ID, Param: param, Via: via}
	s.Run(c)
	if r.opts.OnInvoke != nil {
		r.opts.OnInvoke(c)
	}
}

// Prompt returns the current read-only parameter step.
func (r *Registry) Prompt() ui.Reader[PromptState] { return r.prompt }

// SubmitPrompt rechecks availability and runs the pending action once on success.
func (r *Registry) SubmitPrompt(value string) bool {
	p := r.prompt.Peek()
	s := r.byID[p.ActionID]
	if p.Phase != PromptActive || !r.available(s) {
		return false
	}
	if p.Error = s.Params.validate(value); p.Error != "" {
		r.prompt.Set(p)
		return false
	}
	r.CancelPrompt()
	r.run(s, value, p.Via)
	return true
}

// CancelPrompt discards the pending invocation.
func (r *Registry) CancelPrompt() {
	if r.prompt.Peek().Phase == PromptActive {
		r.prompt.Set(PromptState{})
	}
}
