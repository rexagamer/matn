package rank

import "testing"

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
