package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// GapStatus classifies the outcome of one mutant site under TestOracle*.
type GapStatus string

const (
	StatusKilled           GapStatus = "killed"
	StatusTimeout          GapStatus = "timeout"
	StatusUnreached        GapStatus = "unreached"
	StatusBranchNeverTaken GapStatus = "branch-never-taken"
	StatusSurvived         GapStatus = "survived"
)

// Config controls an oraclegaps audit run.
type Config struct {
	Dir        string
	Patterns   []string
	FileFilter string
	RunRegex   string
	MaxMutants int
	Workers    int
	Timeout    time.Duration
	OnPackage  func(PackageReport)
}

// MutantResult holds the classified verdict for a single MutantSite.
type MutantResult struct {
	Site     MutantSite
	Status   GapStatus
	SiteBits uint8
	IfBits   uint8
	Duration time.Duration
}

// PackageReport summarizes all mutant outcomes for one Go package.
type PackageReport struct {
	ImportPath       string
	Dir              string
	SkippedNoOracles bool
	BaselineDuration time.Duration
	Total            int
	Killed           int
	Timeout          int
	Unreached        int
	BranchNeverTaken int
	Survived         int
	Results          []MutantResult
}

type goListPackage struct {
	ImportPath   string
	Name         string
	Dir          string
	GoFiles      []string
	TestGoFiles  []string
	XTestGoFiles []string
}

type goOverlay struct {
	Replace map[string]string `json:"Replace"`
}

func readSourceBytes(path string) ([]byte, error) {
	return os.ReadFile(path)
}

// RunAudit executes disk-clean mutant-schemata fault injection across cfg.Patterns.
func RunAudit(ctx context.Context, cfg Config) ([]PackageReport, error) {
	if cfg.Dir == "" {
		cfg.Dir = "."
	}
	if len(cfg.Patterns) == 0 {
		cfg.Patterns = []string{"./..."}
	}
	if cfg.RunRegex == "" {
		cfg.RunRegex = "^TestOracle"
	}
	if cfg.Workers <= 0 {
		cfg.Workers = min(max(runtime.GOMAXPROCS(0), 1), 16)
	}

	pkgs, err := listPackages(ctx, cfg.Dir, cfg.Patterns)
	if err != nil {
		return nil, err
	}

	reports := make([]PackageReport, 0, len(pkgs))
	for _, pkg := range pkgs {
		if !packageHasOracleTests(pkg) {
			reports = append(reports, PackageReport{
				ImportPath:       pkg.ImportPath,
				Dir:              pkg.Dir,
				SkippedNoOracles: true,
			})
			continue
		}
		rep, err := auditSinglePackage(ctx, cfg, pkg)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", pkg.ImportPath, err)
		}
		if cfg.OnPackage != nil {
			cfg.OnPackage(rep)
		}
		reports = append(reports, rep)
	}
	return reports, nil
}

func listPackages(ctx context.Context, dir string, patterns []string) ([]goListPackage, error) {
	args := append([]string{"list", "-json"}, patterns...)
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = dir
	cmd.Env = withGoWorkOff(os.Environ())
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("go list %v failed: %w\n%s", patterns, err, strings.TrimSpace(stderr.String()))
	}

	dec := json.NewDecoder(&stdout)
	var pkgs []goListPackage
	for {
		var p goListPackage
		if err := dec.Decode(&p); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, fmt.Errorf("decode go list output: %w", err)
		}
		pkgs = append(pkgs, p)
	}
	return pkgs, nil
}

func packageHasOracleTests(pkg goListPackage) bool {
	if len(pkg.GoFiles) == 0 {
		return false
	}
	fset := token.NewFileSet()
	checkList := func(files []string) bool {
		for _, f := range files {
			af, err := parser.ParseFile(fset, filepath.Join(pkg.Dir, f), nil, 0)
			if err != nil {
				continue
			}
			for _, decl := range af.Decls {
				if fn, ok := decl.(*ast.FuncDecl); ok && fn.Recv == nil && strings.HasPrefix(fn.Name.Name, "TestOracle") {
					return true
				}
			}
		}
		return false
	}
	return checkList(pkg.TestGoFiles) || checkList(pkg.XTestGoFiles)
}

func auditSinglePackage(ctx context.Context, cfg Config, pkg goListPackage) (PackageReport, error) {
	rep := PackageReport{
		ImportPath: pkg.ImportPath,
		Dir:        pkg.Dir,
	}

	schemata, err := buildPackageSchemata(pkg.Name, pkg.ImportPath, pkg.Dir, pkg.GoFiles, cfg.FileFilter, cfg.MaxMutants)
	if err != nil {
		return rep, err
	}
	if len(schemata.mutants) == 0 {
		return rep, nil
	}

	tmpDir, err := os.MkdirTemp("", "oraclegaps-*")
	if err != nil {
		return rep, fmt.Errorf("mkdirtemp: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	overlay := goOverlay{Replace: make(map[string]string, len(schemata.files))}
	for i, f := range schemata.files {
		dst := filepath.Join(tmpDir, fmt.Sprintf("f_%03d_%s", i, filepath.Base(f.origAbsPath)))
		if err := os.WriteFile(dst, f.content, 0o600); err != nil {
			return rep, fmt.Errorf("write overlay file: %w", err)
		}
		overlay.Replace[f.origAbsPath] = dst
	}

	overlayPath := filepath.Join(tmpDir, "overlay.json")
	rawOverlay, err := json.Marshal(overlay)
	if err != nil {
		return rep, err
	}
	if err := os.WriteFile(overlayPath, rawOverlay, 0o600); err != nil {
		return rep, err
	}

	binName := "pkg.test"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	testBin := filepath.Join(tmpDir, binName)

	compileCmd := exec.CommandContext(ctx, "go", "test", "-c", "-overlay", overlayPath, "-o", testBin, pkg.Dir)
	compileCmd.Dir = cfg.Dir
	compileCmd.Env = withGoWorkOff(os.Environ())
	if out, err := compileCmd.CombinedOutput(); err != nil {
		return rep, fmt.Errorf("compile overlay test binary failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}

	// Run baseline (ORACLEGAPS_MUTANT=0) to record reach/branch telemetry and baseline duration.
	telemetryPath := filepath.Join(tmpDir, "telemetry.bin")
	baseRunPattern := cfg.RunRegex + "|^TestOracleZz999999OracleGapsDump$"
	baseStart := time.Now()
	baseCmd := exec.CommandContext(ctx, testBin, "-test.run", baseRunPattern, "-test.count=1")
	baseCmd.Dir = pkg.Dir
	baseCmd.Env = append(withGoWorkOff(os.Environ()),
		"ORACLEGAPS_MUTANT=0",
		"ORACLEGAPS_TELEMETRY="+telemetryPath,
	)
	if out, err := baseCmd.CombinedOutput(); err != nil {
		return rep, fmt.Errorf("baseline TestOracle run failed: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	rep.BaselineDuration = time.Since(baseStart)

	siteBits, ifBits, err := readTelemetryFile(telemetryPath, len(schemata.mutants)+1, max(schemata.ifCount, 1))
	if err != nil {
		return rep, err
	}

	perMutTimeout := cfg.Timeout
	if perMutTimeout <= 0 {
		perMutTimeout = max(5*time.Second, 10*rep.BaselineDuration)
	}

	results := make([]MutantResult, len(schemata.mutants))
	var activeIdx []int
	for i, m := range schemata.mutants {
		sb := siteBits[m.ID]
		var ib uint8
		if m.IfID >= 0 && m.IfID < len(ifBits) {
			ib = ifBits[m.IfID]
		}
		results[i] = MutantResult{
			Site:     m,
			SiteBits: sb,
			IfBits:   ib,
		}
		if sb == 0 {
			results[i].Status = StatusUnreached
			continue
		}
		// Guard bypass replaces cond with false; if cond only ever evaluated false (bit 2), bypassing is untaken.
		if m.Kind == KindGuardBypass && sb == 2 {
			results[i].Status = StatusBranchNeverTaken
			continue
		}
		activeIdx = append(activeIdx, i)
	}

	// Execute active mutants against the pre-compiled binary in parallel.
	baseEnv := withGoWorkOff(os.Environ())
	jobs := make(chan int, len(activeIdx))
	for _, idx := range activeIdx {
		jobs <- idx
	}
	close(jobs)

	workers := min(cfg.Workers, max(len(activeIdx), 1))
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				m := results[idx].Site
				status, dur := executeMutant(ctx, testBin, pkg.Dir, cfg.RunRegex, m, results[idx].SiteBits, results[idx].IfBits, perMutTimeout, baseEnv)
				results[idx].Status = status
				results[idx].Duration = dur
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return rep, err
	}

	rep.Total = len(results)
	rep.Results = results
	for _, r := range results {
		switch r.Status {
		case StatusKilled:
			rep.Killed++
		case StatusTimeout:
			rep.Timeout++
		case StatusUnreached:
			rep.Unreached++
		case StatusBranchNeverTaken:
			rep.BranchNeverTaken++
		case StatusSurvived:
			rep.Survived++
		}
	}
	return rep, nil
}

func executeMutant(parentCtx context.Context, testBin, pkgDir, runRegex string, m MutantSite, siteBits, ifBits uint8, timeout time.Duration, baseEnv []string) (GapStatus, time.Duration) {
	mutCtx, cancel := context.WithTimeout(parentCtx, timeout)
	defer cancel()

	start := time.Now()
	cmd := exec.CommandContext(mutCtx, testBin, "-test.run", runRegex, "-test.count=1", "-test.failfast")
	cmd.Dir = pkgDir
	cmd.Env = append(append([]string(nil), baseEnv...),
		"ORACLEGAPS_MUTANT="+strconv.Itoa(m.ID),
		"ORACLEGAPS_TELEMETRY=",
	)
	err := cmd.Run()
	dur := time.Since(start)

	if errors.Is(mutCtx.Err(), context.DeadlineExceeded) {
		return StatusTimeout, dur
	}
	if err != nil {
		return StatusKilled, dur
	}
	if (m.IsBoolSite && (siteBits == 1 || siteBits == 2)) || (m.IfID >= 0 && (ifBits == 1 || ifBits == 2)) {
		return StatusBranchNeverTaken, dur
	}
	return StatusSurvived, dur
}

func readTelemetryFile(path string, wantSites, wantIfs int) ([]uint8, []uint8, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, fmt.Errorf("read baseline telemetry (did -run match any TestOracle?): %w", err)
	}
	if len(raw) < 8 {
		return nil, nil, errors.New("corrupt telemetry header")
	}
	nSites := int(binary.LittleEndian.Uint32(raw[0:4]))
	nIfs := int(binary.LittleEndian.Uint32(raw[4:8]))
	if nSites != wantSites || nIfs != wantIfs || len(raw) != 8+nSites+nIfs {
		return nil, nil, fmt.Errorf("telemetry size mismatch: got (%d,%d,%d), want (%d,%d)", nSites, nIfs, len(raw), wantSites, wantIfs)
	}
	sites := make([]uint8, nSites)
	copy(sites, raw[8:8+nSites])
	ifs := make([]uint8, nIfs)
	copy(ifs, raw[8+nSites:])
	return sites, ifs, nil
}

func withGoWorkOff(env []string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if strings.HasPrefix(kv, "GOWORK=") ||
			strings.HasPrefix(kv, "ORACLEGAPS_MUTANT=") ||
			strings.HasPrefix(kv, "ORACLEGAPS_TELEMETRY=") {
			continue
		}
		out = append(out, kv)
	}
	return append(out, "GOWORK=off")
}
