package rx_test

import (
	"strconv"
	"testing"

	"github.com/yaudahsi/rx"
)

func benchTree(b *testing.B, patterns []string) *rx.Tree[string] {
	b.Helper()
	tr := rx.New[string]()
	for _, pattern := range patterns {
		if err := tr.TryAdd(pattern, pattern); err != nil {
			b.Fatalf("TryAdd(%q): %v", pattern, err)
		}
	}
	return tr
}

func manyStatic(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "/api/v1/resource" + strconv.Itoa(i)
	}
	return out
}

func BenchmarkTreeStatic(b *testing.B) {
	tr := benchTree(b, manyStatic(100))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tr.Lookup("/api/v1/resource42")
	}
}

func BenchmarkMapStatic(b *testing.B) {
	m := make(map[string]string, 100)
	for _, pattern := range manyStatic(100) {
		m[pattern] = pattern
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = m["/api/v1/resource42"]
	}
}

func BenchmarkTreeParam(b *testing.B) {
	tr := benchTree(b, []string{"/api/v1/users/:id"})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tr.Lookup("/api/v1/users/12345")
	}
}

func BenchmarkTreeCatchAll(b *testing.B) {
	tr := benchTree(b, []string{"/static/*path"})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tr.Lookup("/static/css/app/main.css")
	}
}

func BenchmarkTreeBacktrack(b *testing.B) {
	tr := benchTree(b, []string{
		"/api/v1/resource42/detail",
		"/api/:version/:resource/:action",
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tr.Lookup("/api/v1/resource42/detail")
	}
}

func BenchmarkTreeParallel(b *testing.B) {
	tr := benchTree(b, manyStatic(100))
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			tr.Lookup("/api/v1/resource42")
		}
	})
}

func BenchmarkTreeDeepStatic(b *testing.B) {
	pattern := ""
	for i := 0; i < 40; i++ {
		pattern += "/segment" + strconv.Itoa(i)
	}
	tr := benchTree(b, []string{pattern})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tr.Lookup(pattern)
	}
}

func BenchmarkTreeWalk(b *testing.B) {
	tr := benchTree(b, manyStatic(100))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		tr.Walk(func(string, string) bool { return true })
	}
}
