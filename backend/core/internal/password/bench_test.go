package password

import "testing"

const benchmarkPassword = "benchmark password value"

func BenchmarkHash(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := Hash(benchmarkPassword); err != nil {
			b.Fatalf("Hash() вернул ошибку: %v", err)
		}
	}
}

func BenchmarkVerify(b *testing.B) {
	encoded, err := Hash(benchmarkPassword)
	if err != nil {
		b.Fatalf("Hash() вернул ошибку: %v", err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		ok, err := Verify(benchmarkPassword, encoded)
		if err != nil || !ok {
			b.Fatalf("Verify() вернул ошибку или отказ: ok=%t err=%v", ok, err)
		}
	}
}

func BenchmarkHashParallel(b *testing.B) {
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			if _, err := Hash(benchmarkPassword); err != nil {
				b.Fatalf("Hash() вернул ошибку: %v", err)
			}
		}
	})
}
