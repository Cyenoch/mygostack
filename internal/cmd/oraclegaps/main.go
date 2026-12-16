// Command oraclegaps runs a disk-clean Go AST mutant-schemata audit against TestOracle* suites.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"time"
)

func main() {
	var (
		pkgFlag     = flag.String("pkg", "./...", "comma-separated Go package pattern(s) to audit")
		fileFlag    = flag.String("file", "", "optional filename substring filter within target packages")
		runFlag     = flag.String("run", "^TestOracle", "test regex passed to -test.run")
		maxFlag     = flag.Int("max-mutants", 0, "optional cap on mutants per package (0 = all)")
		workersFlag = flag.Int("workers", min(max(runtime.GOMAXPROCS(0), 1), 16), "parallel mutant runner workers")
		timeoutFlag = flag.Duration("timeout", 0, "per-mutant timeout override (0 = max(5s, 10x baseline))")
		dirFlag     = flag.String("dir", ".", "working directory for go list and go test")
		showAllGaps = flag.Bool("all-gaps", false, "also print individual branch-never-taken and unreached sites")
	)
	flag.Parse()

	var patterns []string
	for part := range strings.SplitSeq(*pkgFlag, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			patterns = append(patterns, trimmed)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	reports, err := RunAudit(ctx, Config{
		Dir:        *dirFlag,
		Patterns:   patterns,
		FileFilter: *fileFlag,
		RunRegex:   *runFlag,
		MaxMutants: *maxFlag,
		Workers:    *workersFlag,
		Timeout:    *timeoutFlag,
		OnPackage: func(rep PackageReport) {
			printSinglePackageReport(os.Stdout, rep, *showAllGaps)
		},
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "oraclegaps: %v\n", err)
		os.Exit(1)
	}

	printSummary(os.Stdout, reports)
}

func printReports(w io.Writer, reports []PackageReport, showAllGaps bool) {
	for _, rep := range reports {
		printSinglePackageReport(w, rep, showAllGaps)
	}
	printSummary(w, reports)
}

func printSinglePackageReport(w io.Writer, rep PackageReport, showAllGaps bool) {
	if rep.SkippedNoOracles {
		return
	}
	fmt.Fprintf(w, "=== %s (baseline %s) ===\n", rep.ImportPath, rep.BaselineDuration.Round(time.Millisecond))
	fmt.Fprintf(w, "  total=%d  killed=%d  timeout=%d  survived=%d  branch-never-taken=%d  unreached=%d\n",
		rep.Total, rep.Killed, rep.Timeout, rep.Survived, rep.BranchNeverTaken, rep.Unreached)

	for _, r := range rep.Results {
		switch r.Status {
		case StatusSurvived:
			fmt.Fprintf(w, "  [survived] %s:%d:%d  (%s)  |  %s\n",
				r.Site.File, r.Site.Line, r.Site.Col, r.Site.OpDesc, r.Site.Snippet)
		case StatusTimeout:
			fmt.Fprintf(w, "  [timeout]  %s:%d:%d  (%s)  |  %s\n",
				r.Site.File, r.Site.Line, r.Site.Col, r.Site.OpDesc, r.Site.Snippet)
		case StatusBranchNeverTaken, StatusUnreached:
			if showAllGaps {
				fmt.Fprintf(w, "  [%s] %s:%d:%d  (%s)  |  %s\n",
					r.Status, r.Site.File, r.Site.Line, r.Site.Col, r.Site.OpDesc, r.Site.Snippet)
			}
		}
	}
}

func printSummary(w io.Writer, reports []PackageReport) {
	var totMut, totKill, totTO, totSurv, totBNT, totUnreach, auditedPkgs int
	for _, rep := range reports {
		if rep.SkippedNoOracles {
			continue
		}
		auditedPkgs++
		totMut += rep.Total
		totKill += rep.Killed
		totTO += rep.Timeout
		totSurv += rep.Survived
		totBNT += rep.BranchNeverTaken
		totUnreach += rep.Unreached
	}
	fmt.Fprintf(w, "\nSummary (%d package(s)): total=%d killed=%d timeout=%d survived=%d branch-never-taken=%d unreached=%d\n",
		auditedPkgs, totMut, totKill, totTO, totSurv, totBNT, totUnreach)
}
