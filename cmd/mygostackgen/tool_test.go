package main

import (
	"strings"
	"testing"
)

func TestToolSchemaGenerationAndIntegration(t *testing.T) {
	dir := module(t)
	write(t, dir, "tools.go", `package demo

import (
	rawjson "encoding/json"
	"time"
)

// Shadow "json" at package scope to verify mygostackgen aliases encoding/json safely.
var json int

type localSchemaCheck interface {
	ToolMetadata() (string, string)
	ToolSchema() rawjson.RawMessage
}

type FilterSpec struct {
	// Inclusive minimum latency in milliseconds.
	MinLatency float64 `+"`json:\"min_latency\" tool:\"enum=0.5|1.5|10\"`"+`
	Active     bool    `+"`json:\"active\"`"+`
}

// SearchClusterLogs queries structured logs across regional deployments.
//mygostack:tool name=search_cluster_logs
type SearchClusterLogs struct {
	// Target deployment cluster.
	Cluster   string             `+"`json:\"cluster\" tool:\"enum=prod-us|prod-eu|canary\"`"+`
	Limit     int                `+"`json:\"limit,omitempty\" tool:\"desc='Max rows, capped at 500',enum=10|50|100\"`"+`
	Services  []string           `+"`json:\"services\"`"+`
	Labels    map[string]int     `+"`json:\"labels,omitempty\"`"+`
	Filter    FilterSpec         `+"`json:\"filter\"`"+`
	Cursor    *string            `+"`json:\"cursor\" tool:\"enum=start|next\"`"+`
	Since     time.Time          `+"`json:\"since,omitempty\"`"+`
	PatchBlob []byte             `+"`json:\"patch_blob,omitempty\"`"+`
	Extra     rawjson.RawMessage `+"`json:\"extra,omitempty\"`"+`
	Ignored   string             `+"`json:\"-\"`"+`
	internal  int
}

//mygostack:tool desc="Ping health endpoint"
type HTTPProbe struct {
	Host string
}

// Verify first-run stub methods and generated constants type-check cleanly before bindings exist.
var _ localSchemaCheck = SearchClusterLogs{}
var _ = SearchClusterLogsToolName
var _ = SearchClusterLogsToolSchema
`)

	write(t, dir, "tools_test.go", `package demo

import (
	"context"
	stdjson "encoding/json"
	"slices"
	"testing"

	"github.com/Cyenoch/mygostack/ai"
)

func TestGeneratedToolSchemaAndDefineToolAutoDiscovery(t *testing.T) {
	var _ ai.SchemaProvider = SearchClusterLogs{}
	var _ ai.ToolDescriber = SearchClusterLogs{}

	registeredSearchTool := ai.DefineTool(ai.ToolSpec[SearchClusterLogs, int]{
		Execute: func(_ context.Context, in SearchClusterLogs) (int, error) {
			return in.Limit, nil
		},
	})

	if SearchClusterLogsToolName != "search_cluster_logs" {
		t.Fatalf("SearchClusterLogsToolName = %q", SearchClusterLogsToolName)
	}
	if HTTPProbeToolName != "http_probe" {
		t.Fatalf("HTTPProbeToolName = %q, want http_probe", HTTPProbeToolName)
	}
	pName, pDesc := (HTTPProbe{}).ToolMetadata()
	if pName != "http_probe" || pDesc != "Ping health endpoint" {
		t.Fatalf("HTTPProbe metadata = (%q, %q)", pName, pDesc)
	}

	if registeredSearchTool.Name() != "search_cluster_logs" {
		t.Fatalf("registeredSearchTool.Name() = %q", registeredSearchTool.Name())
	}
	if registeredSearchTool.Description() != "SearchClusterLogs queries structured logs across regional deployments." {
		t.Fatalf("registeredSearchTool.Description() = %q", registeredSearchTool.Description())
	}

	var schema map[string]any
	if err := stdjson.Unmarshal(registeredSearchTool.Schema(), &schema); err != nil {
		t.Fatalf("invalid generated JSON schema: %v\nraw=%s", err, registeredSearchTool.Schema())
	}
	if schema["type"] != "object" || schema["additionalProperties"] != false {
		t.Fatalf("unexpected root schema: %v", schema)
	}

	reqAny, _ := schema["required"].([]any)
	var req []string
	for _, r := range reqAny {
		req = append(req, r.(string))
	}
	wantReq := []string{"cluster", "services", "filter"}
	if !slices.Equal(req, wantReq) {
		t.Fatalf("required = %v, want %v", req, wantReq)
	}

	props := schema["properties"].(map[string]any)
	if _, hasIgnored := props["Ignored"]; hasIgnored {
		t.Fatal("json:\"-\" field should be excluded")
	}
	if _, hasInternal := props["internal"]; hasInternal {
		t.Fatal("unexported field should be excluded")
	}

	clusterProp := props["cluster"].(map[string]any)
	if clusterProp["type"] != "string" || clusterProp["description"] != "Target deployment cluster." {
		t.Fatalf("unexpected cluster prop: %v", clusterProp)
	}

	limitProp := props["limit"].(map[string]any)
	if limitProp["type"] != "integer" || limitProp["description"] != "Max rows, capped at 500" {
		t.Fatalf("unexpected limit prop: %v", limitProp)
	}

	cursorProp := props["cursor"].(map[string]any)
	cursorTypes := cursorProp["type"].([]any)
	if len(cursorTypes) != 2 || cursorTypes[0] != "string" || cursorTypes[1] != "null" {
		t.Fatalf("pointer field cursor should have nullable type [string, null], got %v", cursorProp)
	}
	cursorEnum := cursorProp["enum"].([]any)
	if len(cursorEnum) != 3 || cursorEnum[2] != nil {
		t.Fatalf("nullable pointer enum should permit null, got %v", cursorEnum)
	}

	labelsProp := props["labels"].(map[string]any)
	addProps := labelsProp["additionalProperties"].(map[string]any)
	if labelsProp["type"] != "object" || addProps["type"] != "integer" {
		t.Fatalf("unexpected map schema: %v", labelsProp)
	}

	filterProp := props["filter"].(map[string]any)
	filterProps := filterProp["properties"].(map[string]any)
	minLat := filterProps["min_latency"].(map[string]any)
	if minLat["type"] != "number" || minLat["description"] != "Inclusive minimum latency in milliseconds." {
		t.Fatalf("unexpected nested struct field: %v", minLat)
	}

	// Execute registeredSearchTool via ai.Tool interface and verify WithSchema override works too.
	out, err := registeredSearchTool.ExecuteRaw(context.Background(), stdjson.RawMessage(`+"`{\"cluster\":\"prod-us\",\"limit\":50,\"services\":[\"api\"],\"filter\":{\"min_latency\":1.5,\"active\":true}}`"+`))
	if err != nil || string(out) != "50" {
		t.Fatalf("ExecuteRaw = (%s, %v), want (50, nil)", out, err)
	}

	overridden := ai.DefineTool(ai.ToolSpec[HTTPProbe, string]{
		Execute: func(_ context.Context, p HTTPProbe) (string, error) { return p.Host, nil },
	}, ai.WithSchema(stdjson.RawMessage(`+"`{\"type\":\"object\"}`"+`)))
	if string(overridden.Schema()) != `+"`{\"type\":\"object\"}`"+` {
		t.Fatalf("WithSchema override failed: %s", overridden.Schema())
	}
}
`)

	testGenerated(t, dir, "tools_mygostack_gen.go")
}

func TestToolValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want string
	}{
		{
			name: "non_string_map_key",
			src: `package demo
//mygostack:tool
type Bad struct { M map[int]string }
`,
			want: "map key must be a string type",
		},
		{
			name: "recursive_struct",
			src: `package demo
//mygostack:tool
type Node struct { Next *Node }
`,
			want: "recursive struct type Node is not supported",
		},
		{
			name: "invalid_integer_enum",
			src: `package demo
//mygostack:tool
type Bad struct { Count int ` + "`tool:\"enum=1|abc\"`" + ` }
`,
			want: "invalid integer enum value",
		},
		{
			name: "bool_enum_rejected",
			src: `package demo
//mygostack:tool
type Bad struct { Ok bool ` + "`tool:\"enum=true|false\"`" + ` }
`,
			want: "enum requires a string, integer, or float field",
		},
		{
			name: "unknown_tool_tag_option",
			src: `package demo
//mygostack:tool
type Bad struct { Name string ` + "`tool:\"bogus=1\"`" + ` }
`,
			want: "unknown tool tag option",
		},
		{
			name: "duplicate_json_property",
			src: `package demo
//mygostack:tool
type Bad struct {
	A string ` + "`json:\"same\"`" + `
	B string ` + "`json:\"same\"`" + `
}
`,
			want: "duplicate JSON property",
		},
		{
			name: "duplicate_tool_name",
			src: `package demo
//mygostack:tool name=dup_tool
type A struct { X string }
//mygostack:tool name=dup_tool
type B struct { Y string }
`,
			want: "duplicate tool name",
		},
		{
			name: "embedded_field_rejected",
			src: `package demo
type Base struct { ID string }
//mygostack:tool
type Bad struct { Base }
`,
			want: "embedded struct fields are not supported",
		},
		{
			name: "unknown_directive_option",
			src: `package demo
//mygostack:tool foo=bar
type Bad struct { X string }
`,
			want: "unknown tool directive option",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := module(t)
			write(t, dir, "bad.go", tc.src)
			err := generate(dir, "")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("generate() err = %v, want substring %q", err, tc.want)
			}
		})
	}
}
