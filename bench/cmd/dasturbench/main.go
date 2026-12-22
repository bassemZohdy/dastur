// Command dasturbench runs the benchmark of README section 5.10 and prints the
// measured tables as Markdown:
//
//	go run ./bench/cmd/dasturbench -duration 10s -hardware "4 vCPU, 16 GB" > tables.md
//
// Two more scenarios are chosen with -scenario: analytics (the analytics
// report over a large decision store; PostgreSQL when DASTUR_BENCH_DATABASE_URL is
// set, else the memory store) and examples (the example policies with and
// without the rule index, scaled to many rules).
//
// The default scenario, load, exits with status 1 when a target is missed, after printing the tables.
package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bassemZohdy/dastur/bench"
)

func main() {
	sizes := flag.String("rules", "10,100,1000", "rules per policy, comma separated")
	duration := flag.Duration("duration", 10*time.Second, "measured time per case")
	warmup := flag.Duration("warmup", 2*time.Second, "warm-up time per case")
	callers := flag.Int("callers", 32, "concurrent callers in the load runs")
	reload := flag.Duration("reload", 500*time.Millisecond, "bundle reload period in the load runs")
	profiles := flag.String("profiles", "", "directory for CPU profiles of cases that miss a p99 target")
	hardware := flag.String("hardware", "Hardware not named", "one line naming the machine")
	scenario := flag.String("scenario", "load", "what to run: load (the tables of README 5.10), interfaces (every adapter beside HTTP and gRPC, one caller, NFR-15), analytics (GET /v1/policies/{id}/analytics over a large decision store; DASTUR_BENCH_DATABASE_URL selects PostgreSQL, else the memory store) or examples (the policies of examples/ with and without the rule index, scaled by cloning rules)")
	records := flag.Int("records", 1000000, "analytics: decision records to seed (the memory store keeps at most 100,000)")
	reps := flag.Int("reps", 30, "analytics: requests per window")
	exDir := flag.String("examples-dir", "examples", "examples: folder of *.policy.json and *.policy.tests.json")
	exSizes := flag.String("examples-rules", "10,100,1000,10000", "examples: rules per scaled policy, comma separated")
	exTime := flag.Duration("examples-time", 200*time.Millisecond, "examples: measured time per case")
	flag.Parse()
	switch *scenario {
	case "load":
	case "interfaces":
		rep, err := bench.RunInterfaces(bench.Options{Sizes: sizesOf(*sizes), Duration: *duration, Warmup: *warmup, Progress: os.Stderr})
		if err != nil {
			fmt.Fprintln(os.Stderr, "dasturbench:", err)
			os.Exit(1)
		}
		fmt.Print(rep.Markdown(*hardware))
		return
	case "analytics":
		rep, err := bench.RunAnalytics(bench.AnalyticsOptions{Records: *records, Reps: *reps, DatabaseURL: os.Getenv("DASTUR_BENCH_DATABASE_URL"), Progress: os.Stderr})
		if err != nil {
			fmt.Fprintln(os.Stderr, "dasturbench:", err)
			os.Exit(2)
		}
		fmt.Print(rep.Markdown(*hardware))
		return
	case "examples":
		var sizes []int
		for _, s := range strings.Split(*exSizes, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil || n < 1 {
				fmt.Fprintf(os.Stderr, "dasturbench: -examples-rules: %q is not a positive number\n", s)
				os.Exit(2)
			}
			sizes = append(sizes, n)
		}
		rep, err := bench.RunExamples(bench.ExamplesOptions{Dir: *exDir, Sizes: sizes, Time: *exTime, Progress: os.Stderr})
		if err != nil {
			fmt.Fprintln(os.Stderr, "dasturbench:", err)
			os.Exit(2)
		}
		fmt.Print(rep.Markdown(*hardware))
		if m := rep.Mismatches(); len(m) > 0 {
			fmt.Fprintln(os.Stderr, "indexed and scanned evaluation differ (a bug):")
			for _, x := range m {
				fmt.Fprintln(os.Stderr, "  "+x)
			}
			os.Exit(1)
		}
		return
	default:
		fmt.Fprintf(os.Stderr, "dasturbench: -scenario: %q is not load, interfaces, analytics or examples\n", *scenario)
		os.Exit(2)
	}
	o := bench.Options{Sizes: sizesOf(*sizes), Duration: *duration, Warmup: *warmup, Concurrency: *callers, Reload: *reload, ProfileDir: *profiles, Progress: os.Stderr}
	rep, err := bench.Run(o)
	if err != nil {
		fmt.Fprintln(os.Stderr, "dasturbench:", err)
		os.Exit(2)
	}
	fmt.Print(rep.Markdown(*hardware))
	if misses := rep.Misses(); len(misses) > 0 {
		fmt.Fprintln(os.Stderr, "targets missed:")
		for _, m := range misses {
			fmt.Fprintln(os.Stderr, "  "+m)
		}
		os.Exit(1)
	}
}

// sizesOf parses the comma separated rule counts of -rules.
func sizesOf(list string) []int {
	var out []int
	for _, s := range strings.Split(list, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n < 1 {
			fmt.Fprintf(os.Stderr, "dasturbench: -rules: %q is not a positive number\n", s)
			os.Exit(2)
		}
		out = append(out, n)
	}
	return out
}
