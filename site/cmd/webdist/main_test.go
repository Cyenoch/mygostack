//go:build !js || !wasm

package main

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"
	"testing"
)

func TestRenderIndexHTMLIncludesSEOAndLoader(t *testing.T) {
	page := renderIndexHTML("site.0123456789ab.wasm", 123456, "v0.5.1")

	required := []string{
		`<title>MyGo Stack — Headless Application Primitives for Go &amp; MyGo</title>`,
		`<meta name="description"`,
		`Go 1.27.3+`,
		`<link rel="canonical" href="https://cyenoch.github.io/mygostack/" />`,
		`<meta property="og:title"`,
		`<meta property="og:url" content="https://cyenoch.github.io/mygostack/" />`,
		`<noscript><style>#loader { display: none !important; }</style></noscript>`,
		`WASM_RAW_BYTES = 123456;`,
		`fetch("./site.0123456789ab.wasm")`,
		`<script src="wasm_exec.js"></script>`,
		`<noscript>`,
		`go get github.com/Cyenoch/mygostack@v0.5.1`,
		`cmd/mygostackgen`,
	}
	for _, want := range required {
		if !strings.Contains(page, want) {
			t.Errorf("index.html missing %q", want)
		}
	}

	packages := []string{
		"router", "query", "form", "db", "ai", "pace",
		"table", "action", "history", "fsm", "selection", "fuzzy",
	}
	for _, pkg := range packages {
		if !strings.Contains(page, "github.com/Cyenoch/mygostack/"+pkg) {
			t.Errorf("noscript summary missing package %q", pkg)
		}
	}

	rootPage := renderIndexHTML("site.0123456789ab.wasm", 123456, "v0.5.1", "/")
	if !strings.Contains(rootPage, `<link rel="canonical" href="https://cyenoch.github.io/" />`) {
		t.Errorf("expected root base canonical URL, got:\n%s", rootPage)
	}
}

func TestGzipBytesRoundTrip(t *testing.T) {
	payload := bytes.Repeat([]byte("mygostack-wasm-chunk-"), 64)
	compressed, err := gzipBytes(payload)
	if err != nil {
		t.Fatal(err)
	}
	if len(compressed) >= len(payload) {
		t.Fatalf("expected compressed size (%d) < raw size (%d)", len(compressed), len(payload))
	}
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	got, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatal("gzip round-trip mismatch")
	}
}
