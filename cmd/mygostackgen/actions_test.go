package main

import (
	"os/exec"
	"strings"
	"testing"
)

func TestActions(t *testing.T) {
	dir := module(t)
	write(t, dir, "keys.go", `package demo
var action, errors int
//mygostack:actions
type Editor struct {
    Save struct{} `+"`action:\"save\" label:\"Save\" shortcut:\"Mod+S;g i\" scope:\"editor\"`"+`
    Open struct{} `+"`action:\"open\" shortcut:\"g\" scope:\"browser\"`"+`
}`)
	write(t, dir, "keys_test.go", `package demo
import (
    "testing"
    act "github.com/Cyenoch/mygostack/action"
)
func TestBinding(t *testing.T) {
    const id act.ID = EditorSaveID
    reg := act.NewRegistry()
    var got act.ID
    h := EditorHandlers{Save:func(c act.ExecContext){got=c.ID}}
    if _,err:=BindEditor(reg,h);err==nil {t.Fatal("accepted incomplete handlers")}
    h.Open=h.Save
    stop,err:=BindEditor(reg,h)
    if err!=nil {t.Fatal(err)}
    if reg.Invoke(id,act.SourceAPI) {t.Fatal("missing scope")}
    defer reg.PushScope("editor")()
    if !reg.Invoke(id,act.SourceAPI) || got!="save" {t.Fatal(got)}
    groups := reg.CheatSheet(true)
    if len(groups)!=1 || len(groups[0].Entries)!=1 || len(groups[0].Entries[0].Shortcuts)!=2 {t.Fatal(groups)}
    stop()
    if reg.Invoke(id,act.SourceAPI) {t.Fatal("binding leaked")}
}`)
	testGenerated(t, dir, "keys_mygostack_gen.go")
}

func TestActionConflictCLI(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.go", "package demo\n//mygostack:actions\ntype A struct { GoTo int `action:\"go\" shortcut:\"g i\" scope:\"editor\"` }")
	write(t, dir, "b.go", "package demo\n//mygostack:actions\ntype B struct {\n  Back int `action:\"back\" shortcut:\"Mod+K;g\"` }")
	msg, err := exec.Command("go", "run", ".", "-dir", dir).CombinedOutput()
	if err == nil || !strings.Contains(string(msg), "a.go:3:") || !strings.Contains(string(msg), "b.go:4:") || !strings.Contains(string(msg), "PrefixShadow") {
		t.Fatalf("%v: %s", err, msg)
	}
}

func TestInvalidActions(t *testing.T) {
	const start = "//mygostack:actions\ntype A struct { First int `action:\"a\" shortcut:\"Mod+K;g\" scope:\"editor\"`\n Second int "
	for _, tc := range []struct{ tag, want string }{
		{`action:"b" shortcut:"CmdOrCtrl+K" scope:"editor"`, "Duplicate"},
		{`action:"b" shortcut:"Ctrl+K"`, "Duplicate"},
		{`action:"b" shortcut:"Ctrl+K Ctrl+S"`, "PrefixShadow"},
		{`action:"b" shortcut:"Cmd+K"`, "Duplicate"},
		{`action:"b" shortcut:"Super+K Cmd+S"`, "PrefixShadow"},
		{`action:"b" shortcut:"g i"`, "PrefixShadow"},
		{`action:"b" shortcut:"Mod+Invalid"`, "shortcut"},
		{`action:"b" shortcut:"A;"`, "empty chord"},
		{`action:"a"`, "duplicate"},
		{`label:"X"`, "action"},
	} {
		invalid(t, start+"`"+tc.tag+"`}", "4:", tc.want)
	}
	invalid(t, "var BindEdit int\n//mygostack:actions\ntype Edit struct{ Save int `action:\"save\"` }", "2:", "BindEdit")
}

func TestPortableChordSequence(t *testing.T) {
	const src = "//mygostack:actions\ntype Keys struct {\n A int `action:\"a\" shortcut:\"Mod+K CommandOrControl+S\"`\n B int `action:\"b\" shortcut:\"Ctrl+K Ctrl+S\"` }"
	invalid(t, src, "5:", "Duplicate")
	dir := t.TempDir()
	write(t, dir, "keys.go", "package demo\n"+strings.Replace(src, "Ctrl+K Ctrl+S", "Cmd+K Ctrl+S", 1))
	if err := generate(dir, ""); err != nil {
		t.Fatal(err)
	}
}
