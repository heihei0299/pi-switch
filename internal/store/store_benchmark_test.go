package store

import (
	"path/filepath"
	"testing"
)

func BenchmarkGetDB(b *testing.B) {
	path := filepath.Join(b.TempDir(), "requests.db")
	b.Setenv("PI_SWITCH_DB", path)
	if _, err := ResetForTest(path); err != nil {
		b.Fatal(err)
	}
	b.Cleanup(Close)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := GetDB(); err != nil {
			b.Fatal(err)
		}
	}
}
