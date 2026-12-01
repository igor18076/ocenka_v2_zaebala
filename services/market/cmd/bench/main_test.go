package main

import "testing"

func TestParseSLOTargetMS(t *testing.T) {
	cases := []struct {
		slo  string
		want float64
	}{
		{"p95 <= 2s", 2000},
		{"p95 <= 5s", 5000},
		{"p95 <= 500ms", 500},
		{"P95 <= 1.5s", 1500},
		{"", 0},
		{"p95 <= abc", 0},
	}
	for _, c := range cases {
		if got := parseSLOTargetMS(c.slo); got != c.want {
			t.Errorf("parseSLOTargetMS(%q) = %v, want %v", c.slo, got, c.want)
		}
	}
}

// SLO должен учитывать и задержку, и ошибки: значения ниже, на уровне и выше
// порога — вместе с ошибочными запросами и таймаутами.
func TestEvaluateSLO(t *testing.T) {
	const slo = "p95 <= 2s"
	cases := []struct {
		name      string
		p95       float64
		samples   int
		errors    int
		timeouts  int
		achieved  bool
		latencyOK bool
		errorsOK  bool
	}{
		{"below threshold", 1500, 100, 0, 0, true, true, true},
		{"exactly at threshold", 2000, 100, 0, 0, true, true, true},
		{"above threshold", 2001, 100, 0, 0, false, false, true},
		{"latency ok but one error", 1500, 100, 1, 0, false, true, false},
		{"latency ok but timeout", 1500, 100, 1, 1, false, true, false},
		{"no samples", 0, 0, 0, 0, false, false, true},
	}
	for _, c := range cases {
		achieved, targetMS, latencyOK, errorsOK := evaluateSLO(slo, c.p95, c.samples, c.errors, c.timeouts)
		if targetMS != 2000 {
			t.Errorf("%s: target=%v, want 2000", c.name, targetMS)
		}
		if achieved != c.achieved || latencyOK != c.latencyOK || errorsOK != c.errorsOK {
			t.Errorf("%s: got achieved=%v latencyOK=%v errorsOK=%v, want %v/%v/%v",
				c.name, achieved, latencyOK, errorsOK, c.achieved, c.latencyOK, c.errorsOK)
		}
	}
}

// SLO без заданного порога не может считаться выполненным.
func TestEvaluateSLOWithoutLatencyTarget(t *testing.T) {
	achieved, targetMS, latencyOK, errorsOK := evaluateSLO("", 100, 10, 0, 0)
	if achieved || latencyOK || targetMS != 0 || !errorsOK {
		t.Fatalf("empty SLO: achieved=%v latencyOK=%v target=%v errorsOK=%v", achieved, latencyOK, targetMS, errorsOK)
	}
}

func TestPercentileNearestRank(t *testing.T) {
	values := []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}
	// nearest-rank: p50 = ceil(0.5*10) = 5-й элемент, p95 = 10-й.
	if got := percentile(values, 0.5); got != 5 {
		t.Fatalf("p50=%v, want 5", got)
	}
	if got := percentile(values, 0.95); got != 10 {
		t.Fatalf("p95=%v, want 10", got)
	}
	if got := percentile(nil, 0.95); got != 0 {
		t.Fatalf("empty percentile=%v", got)
	}
}
