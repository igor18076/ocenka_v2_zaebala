package domain

import "testing"

func TestCanonicalJSONIsOrderIndependent(t *testing.T) {
	a := map[string]any{"b": 2, "a": 1, "nested": map[string]any{"y": "z", "x": "w"}}
	b := map[string]any{"nested": map[string]any{"x": "w", "y": "z"}, "a": 1, "b": 2}
	hashA, err := InputHash(a)
	if err != nil {
		t.Fatal(err)
	}
	hashB, err := InputHash(b)
	if err != nil {
		t.Fatal(err)
	}
	if hashA != hashB {
		t.Fatalf("порядок ключей влияет на input_hash: %s != %s", hashA, hashB)
	}
	if len(hashA) != 64 {
		t.Fatalf("input_hash должен быть sha256 hex, получено %d символов", len(hashA))
	}
}

func TestInputHashChangesWithValue(t *testing.T) {
	base := map[string]any{"area": "214.60", "price": "1000"}
	other := map[string]any{"area": "214.61", "price": "1000"}
	a, _ := InputHash(base)
	b, _ := InputHash(other)
	if a == b {
		t.Fatal("разные входы должны давать разный input_hash")
	}
	// Decimal передаётся строкой: "1000" и "1000.00" — разные строки,
	// но одинаковое число; методика обязана нормализовать значения сама.
	same, _ := InputHash(map[string]any{"area": "214.60", "price": "1000"})
	if a != same {
		t.Fatal("одинаковый вход должен давать одинаковый input_hash")
	}
}

func TestHashBytes(t *testing.T) {
	if got := HashBytes([]byte("abc")); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("неверный sha256: %s", got)
	}
}
