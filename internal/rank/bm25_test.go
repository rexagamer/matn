package rank

import (
	"math"
	"testing"
)

func TestNewBM25Defaults(t *testing.T) {
	m := NewBM25(-1, 2.5)
	if m.K1 != DefaultK1 || m.B != DefaultB {
		t.Errorf("NewBM25(-1, 2.5) = %+v, want defaults (K1=%v, B=%v)", m, DefaultK1, DefaultB)
	}
}

func TestBM25IDF(t *testing.T) {
	m := NewBM25(DefaultK1, DefaultB)

	// On small corpora, IDF must stay positive even when a term appears in all docs.
	idfAll := m.IDF(5, 5)
	if idfAll <= 0 {
		t.Errorf("IDF(5, 5) = %v, want > 0", idfAll)
	}

	// Rare terms must receive a higher IDF weight than common terms.
	idfRare := m.IDF(1, 100)
	idfCommon := m.IDF(50, 100)
	if idfRare <= idfCommon {
		t.Errorf("rare IDF (%v) should be greater than common IDF (%v)", idfRare, idfCommon)
	}

	// Invalid boundary inputs must return zero.
	if m.IDF(0, 10) != 0 || m.IDF(2, 0) != 0 {
		t.Errorf("expected 0 IDF for invalid inputs")
	}
}

func TestBM25TermScoreProperties(t *testing.T) {
	m := NewBM25(DefaultK1, DefaultB)

	// Higher term frequency must yield a higher score.
	scoreLowTF := m.TermScore(1, 5, 10, 100, 10.0)
	scoreHighTF := m.TermScore(4, 5, 10, 100, 10.0)
	if scoreHighTF <= scoreLowTF {
		t.Errorf("higher TF score (%v) should exceed lower TF score (%v)", scoreHighTF, scoreLowTF)
	}

	// Shorter, more focused documents must outscore much longer documents at equal TF.
	scoreShort := m.TermScore(1, 5, 5, 100, 20.0)
	scoreLong := m.TermScore(1, 5, 60, 100, 20.0)
	if scoreShort <= scoreLong {
		t.Errorf("shorter doc score (%v) should exceed longer doc score (%v)", scoreShort, scoreLong)
	}
}

func TestBM25FSingleFieldMatchesTFNorm(t *testing.T) {
	tests := []struct {
		name      string
		k1        float64
		b         float64
		tf        int
		docLen    int
		avgDocLen float64
	}{
		{name: "standard_doc", k1: 1.2, b: 0.75, tf: 3, docLen: 7, avgDocLen: 10.5},
		{name: "short_doc", k1: 1.5, b: 0.6, tf: 1, docLen: 2, avgDocLen: 12.0},
		{name: "long_doc", k1: 1.2, b: 0.75, tf: 5, docLen: 80, avgDocLen: 15.0},
		{name: "zero_length_norm", k1: 1.2, b: 0.0, tf: 2, docLen: 50, avgDocLen: 5.0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := NewBM25(tc.k1, tc.b)
			want := m.TFNorm(tc.tf, tc.docLen, tc.avgDocLen)
			got := m.BM25FNorm([]FieldTermInput{{
				TF:        tc.tf,
				Weight:    1.0,
				DocLen:    tc.docLen,
				AvgDocLen: tc.avgDocLen,
			}})
			if math.Abs(got-want) > 1e-12 {
				t.Errorf("BM25FNorm = %.15f, want TFNorm %.15f", got, want)
			}

			wantScore := m.TermScore(tc.tf, 4, tc.docLen, 20, tc.avgDocLen)
			gotScore := m.FieldTermScore([]FieldTermInput{{
				TF:        tc.tf,
				Weight:    1.0,
				DocLen:    tc.docLen,
				AvgDocLen: tc.avgDocLen,
			}}, 4, 20)
			if math.Abs(gotScore-wantScore) > 1e-12 {
				t.Errorf("FieldTermScore = %.15f, want TermScore %.15f", gotScore, wantScore)
			}
		})
	}
}

func TestBM25FFieldWeightingAndSaturation(t *testing.T) {
	m := NewBM25(DefaultK1, DefaultB)

	// Matching in a title field (weight 3.0) must outscore an identical match in description (weight 1.0).
	titleScore := m.BM25FNorm([]FieldTermInput{{TF: 1, Weight: 3.0, DocLen: 5, AvgDocLen: 5.0}})
	descScore := m.BM25FNorm([]FieldTermInput{{TF: 1, Weight: 1.0, DocLen: 5, AvgDocLen: 5.0}})
	if titleScore <= descScore {
		t.Errorf("title score (%v) should exceed description score (%v)", titleScore, descScore)
	}

	// Cross-field saturation must stay below k1 + 1 and below naive per-field BM25 summation.
	f1 := FieldTermInput{TF: 2, Weight: 1.0, DocLen: 10, AvgDocLen: 10.0}
	f2 := FieldTermInput{TF: 2, Weight: 1.0, DocLen: 10, AvgDocLen: 10.0}
	combined := m.BM25FNorm([]FieldTermInput{f1, f2})
	naiveSum := m.TFNorm(2, 10, 10.0) + m.TFNorm(2, 10, 10.0)

	if combined >= m.K1+1.0 {
		t.Errorf("combined BM25FNorm (%v) must stay below asymptotic ceiling (%v)", combined, m.K1+1.0)
	}
	if combined >= naiveSum {
		t.Errorf("combined BM25FNorm (%v) must stay below naive sum (%v)", combined, naiveSum)
	}
}

func TestBM25FInvalidInputs(t *testing.T) {
	m := NewBM25(DefaultK1, 1.0)

	if got := m.BM25FNorm(nil); got != 0 {
		t.Errorf("BM25FNorm(nil) = %v, want 0", got)
	}
	if got := m.FieldTermScore([]FieldTermInput{{TF: 1, Weight: 1.0, DocLen: 5, AvgDocLen: 5.0}}, 0, 10); got != 0 {
		t.Errorf("FieldTermScore with df=0 = %v, want 0", got)
	}

	zeroCases := []FieldTermInput{
		{TF: 0, Weight: 2.0, DocLen: 5, AvgDocLen: 5.0},
		{TF: 1, Weight: 0.0, DocLen: 5, AvgDocLen: 5.0},
		{TF: 1, Weight: 2.0, DocLen: 5, AvgDocLen: 0.0},
		{TF: 1, Weight: 2.0, DocLen: -1, AvgDocLen: 5.0},
		{TF: 1, Weight: 2.0, DocLen: 0, AvgDocLen: 5.0}, // denom == 0 when B == 1.0
	}
	for i, tc := range zeroCases {
		if got := m.WeightedTF(tc); got != 0 {
			t.Errorf("case %d: WeightedTF(%+v) = %v, want 0", i, tc, got)
		}
	}
}
