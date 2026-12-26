package snapshot_test

import (
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/gogpu/naga/ir"
	"github.com/gogpu/naga/msl"
)

// mslCorpusShader is one snapshot-corpus shader prepared the way the MSL
// goldens compile it, with the options that compile uses.
type mslCorpusShader struct {
	name   string
	module *ir.Module
	opts   msl.Options
}

// loadMSLCorpusBench prepares every snapshot-corpus shader the way the MSL
// goldens do: parsed, lowered and override-processed once, outside the loop
// (prepareForBackend), with the options goldenMSLCompile resolves for it. A
// shader the MSL backend cannot write is skipped: the benchmark measures the
// shaders the MSL goldens cover.
func loadMSLCorpusBench(tb testing.TB) []mslCorpusShader {
	tb.Helper()
	var shaders []mslCorpusShader
	skipped := 0
	for _, shader := range loadCorpus(tb) {
		module, err := prepareForBackend(shader.source, shader.name)
		if err != nil {
			skipped++
			continue
		}
		_, opts, err := goldenMSLCompile(module, shader.name)
		if err != nil {
			skipped++
			continue
		}
		shaders = append(shaders, mslCorpusShader{name: shader.name, module: module, opts: opts})
	}
	tb.Logf("msl corpus benchmark: %d shaders included, %d skipped", len(shaders), skipped)
	return shaders
}

// BenchmarkMSLEmitCorpus benchmarks MSL code generation end to end over the
// snapshot corpus, on the shader set and with the options the MSL goldens
// use: parsing, lowering, override processing and option resolution happen
// once before the loop, and msl.Compile is what is timed.
func BenchmarkMSLEmitCorpus(b *testing.B) {
	shaders := loadMSLCorpusBench(b)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, sh := range shaders {
			out, _, err := msl.Compile(sh.module, sh.opts)
			if err != nil {
				b.Fatalf("%s: %v", sh.name, err)
			}
			runtime.KeepAlive(out)
		}
	}
}

// TestMSLCorpusBenchSet pins the benchmark's shader set to the MSL golden
// files: the benchmark must measure exactly the shaders the goldens cover.
func TestMSLCorpusBenchSet(t *testing.T) {
	var bench []string
	for _, sh := range loadMSLCorpusBench(t) {
		bench = append(bench, sh.name)
	}
	entries, err := os.ReadDir(filepath.Join(goldenDir, rustOutMSL))
	if err != nil {
		t.Fatalf("read golden msl directory: %v", err)
	}
	var golden []string
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".msl") {
			golden = append(golden, strings.TrimSuffix(entry.Name(), ".msl"))
		}
	}
	sort.Strings(golden)
	if strings.Join(bench, "\n") != strings.Join(golden, "\n") {
		t.Errorf("benchmark shader set differs from the MSL golden files:\nbench (%d): %v\ngolden (%d): %v",
			len(bench), bench, len(golden), golden)
	}
}
