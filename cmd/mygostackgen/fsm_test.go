package main

import "testing"

func TestFSM(t *testing.T) {
	dir := module(t)
	write(t, dir, "state.go", `package demo
import "fmt"
//mygostack:fsm
type AuthState uint8
const (
    _ AuthState = iota
    Idle
    Loading
    unrelated = 20
)
var _ = MatchAuthState[int]
var label = AuthState.String
var idle = Idle.String()
var _ fmt.Stringer = Idle`)
	write(t, dir, "more.go", "package demo\nconst Ready = AuthState(9)\n")
	write(t, dir, "state_test.go", `package demo
import (
    "testing"
    "slices"
    "strings"
    "github.com/Cyenoch/mygostack/fsm"
)
func TestStates(t *testing.T) {
    b := fsm.New[AuthState, string](Idle)
    b.State(Idle).On("start", Loading)
    b.State(Loading)
    def := b.MustBuild()
    if idle!="Idle" || !strings.Contains(def.Mermaid(label,nil), "Idle --> Loading: start") {t.Fatal("state labels")}
    if !slices.Equal(AllAuthStates(),[]AuthState{Ready,Idle,Loading}) {t.Fatal(AllAuthStates())}
    cases := AuthStateCases[int]{Idle:func() int{return 1}, Loading:func() int{return 2}, Ready:func() int{return 3}}
    if MatchAuthState(Loading,cases)!=2 {t.Fatal("wrong branch")}
    cases.Ready=nil
    defer func(){ if recover()==nil {t.Fatal("incomplete cases accepted")} }()
    MatchAuthState(Idle,cases)
}`)
	testGenerated(t, dir, "state_mygostack_gen.go")
}

func TestInvalidFSM(t *testing.T) {
	const src = "//mygostack:fsm\ntype State int\n"
	invalid(t, src, "2:", "no constants")
	invalid(t, src+"const A State=0\nconst A State=1", "5:", "A")
	invalid(t, src+"const A State=0\nconst B=A", "5:", "duplicate")
	invalid(t, src+"const A State=0\nfunc (*State) String() string {return \"\"}", "5:", "String")
	invalid(t, src+"const A State=0\ntype StateCases struct{}", "5:", "StateCases")
}
