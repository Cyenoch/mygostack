//go:build !js || !wasm

// Command webdist builds the static WebAssembly distribution of the MyGo Stack site.
package main

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"flag"
	"fmt"
	"html"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

//go:embed loader.html
var loaderTemplate string

const (
	defaultVersion = "0.5.1"
	defaultBase    = "/mygostack"
)

func main() {
	outDir := flag.String("out", "dist/web", "Output directory for static web distribution")
	version := flag.String("version", defaultVersion, "MyGo Stack version displayed in metadata")
	basePath := flag.String("base", defaultBase, "Canonical URL path prefix for SEO metadata")
	flag.Parse()

	stats, err := buildDist(*outDir, *version, *basePath)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Built %s\n  %s:    %d bytes (%.2f MiB)\n  %s.gz: %d bytes (%.2f MiB)\n  index.html:   %d bytes\n",
		*outDir,
		stats.wasmFile, stats.rawWasmBytes, float64(stats.rawWasmBytes)/(1024*1024),
		stats.wasmFile, stats.gzipWasmBytes, float64(stats.gzipWasmBytes)/(1024*1024),
		stats.indexBytes,
	)
}

type distStats struct {
	wasmFile      string
	rawWasmBytes  int64
	gzipWasmBytes int64
	indexBytes    int64
}

func buildDist(outDir, version, basePath string) (distStats, error) {
	if outDir == "" {
		return distStats{}, fmt.Errorf("empty output directory")
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return distStats{}, err
	}

	tmpWasm := filepath.Join(outDir, "site.wasm")
	if err := compileSiteWasm(tmpWasm); err != nil {
		return distStats{}, err
	}
	wasmData, err := os.ReadFile(tmpWasm)
	if err != nil {
		return distStats{}, err
	}
	if len(wasmData) == 0 {
		return distStats{}, fmt.Errorf("compiled empty site.wasm")
	}

	sum := sha256.Sum256(wasmData)
	wasmName := "site." + hex.EncodeToString(sum[:6]) + ".wasm"
	if err := os.Rename(tmpWasm, filepath.Join(outDir, wasmName)); err != nil {
		return distStats{}, err
	}

	gzData, err := gzipBytes(wasmData)
	if err != nil {
		return distStats{}, err
	}
	if err := os.WriteFile(filepath.Join(outDir, wasmName+".gz"), gzData, 0o644); err != nil {
		return distStats{}, err
	}

	wasmExec, err := readWasmExecJS()
	if err != nil {
		return distStats{}, err
	}
	if err := os.WriteFile(filepath.Join(outDir, "wasm_exec.js"), wasmExec, 0o644); err != nil {
		return distStats{}, err
	}

	indexHTML := renderIndexHTML(wasmName, int64(len(wasmData)), version, basePath)
	if err := os.WriteFile(filepath.Join(outDir, "index.html"), []byte(indexHTML), 0o644); err != nil {
		return distStats{}, err
	}

	return distStats{
		wasmFile:      wasmName,
		rawWasmBytes:  int64(len(wasmData)),
		gzipWasmBytes: int64(len(gzData)),
		indexBytes:    int64(len(indexHTML)),
	}, nil
}

func compileSiteWasm(outPath string) error {
	cmd := exec.Command("go", "build",
		"-trimpath",
		"-tags", "mygo_nodownload,mygo_noinspector",
		"-ldflags", "-s -w -X github.com/egoist/mygo.production=1",
		"-o", outPath,
		"./cmd/site",
	)
	cmd.Env = append(os.Environ(),
		"GOOS=js",
		"GOARCH=wasm",
		"CGO_ENABLED=0",
		"GOWORK=off",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("compile site.wasm: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func readWasmExecJS() ([]byte, error) {
	out, err := exec.Command("go", "env", "GOROOT").Output()
	if err != nil {
		return nil, fmt.Errorf("go env GOROOT: %w", err)
	}
	goroot := strings.TrimSpace(string(out))
	if goroot == "" {
		return nil, fmt.Errorf("empty GOROOT")
	}
	return os.ReadFile(filepath.Join(goroot, "lib", "wasm", "wasm_exec.js"))
}

func gzipBytes(src []byte) ([]byte, error) {
	var buf bytes.Buffer
	zw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := zw.Write(src); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func normalizeBasePath(basePath string) string {
	trimmed := strings.TrimSpace(basePath)
	trimmed = strings.Trim(trimmed, "/")
	if trimmed == "" {
		return ""
	}
	return "/" + trimmed
}

func renderIndexHTML(wasmFile string, rawBytes int64, version string, basePaths ...string) string {
	ver := strings.TrimPrefix(strings.TrimSpace(version), "v")
	if ver == "" {
		ver = defaultVersion
	}
	base := defaultBase
	if len(basePaths) > 0 {
		base = normalizeBasePath(basePaths[0])
	}
	repl := strings.NewReplacer(
		"{{wasm}}", html.EscapeString(wasmFile),
		"{{bytes}}", strconv.FormatInt(rawBytes, 10),
		"{{version}}", html.EscapeString(ver),
		"{{base}}", html.EscapeString(base),
	)
	return repl.Replace(loaderTemplate)
}
