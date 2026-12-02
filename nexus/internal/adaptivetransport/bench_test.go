package adaptivetransport

import "testing"

func BenchmarkRecommendDial_Cold(b *testing.B) {
	e := New()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := e.RecommendDial("core", "cell"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRecommendDial_Measured(b *testing.B) {
	e := New()
	e.RecordPath("core", "cell", PathDirectTCP, 5, 0.5, 0, 1000)
	e.RecordPath("core", "cell", PathWebSocket, 20, 2, 0.01, 200)
	e.RecordPath("core", "cell", PathProxy, 40, 5, 0.02, 100)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := e.RecommendDial("core", "cell"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRecordPath(b *testing.B) {
	e := New()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		e.RecordPath("a", "b", PathDirectTCP, float64(i%100), 1, 0, 500)
	}
}
