package analysis

import (
	"reflect"
	"testing"
)

func TestNormalize(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "arabic_variants_to_persian",
			in:   "گوشي موبايل سامسونگ كره‌اي",
			want: "گوشی موبایل سامسونگ کره‌ای",
		},
		{
			name: "alef_hamza_and_teh_marbuta",
			in:   "آیفون إسلام أخبار مدرسة مؤمن",
			want: "ایفون اسلام اخبار مدرسه مومن",
		},
		{
			name: "persian_and_arabic_digits_to_ascii",
			in:   "مدل ۱۵ پرو و ١٦ مکس",
			want: "مدل 15 پرو و 16 مکس",
		},
		{
			name: "strip_diacritics_and_kashida",
			in:   "ســــلامِ عَلَیکُم و رَحمَةُ الله",
			want: "سلام علیکم و رحمه الله",
		},
		{
			name: "lowercase_latin_and_preserve_zwnj",
			in:   "لپ‌تاپ Apple MacBook PRO",
			want: "لپ\u200cتاپ apple macbook pro",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Normalize(tc.in)
			if got != tc.want {
				t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestTokenize(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "split_persian_and_numeric_script_boundary",
			in:   "ایفون15 pro max256gb",
			want: []string{"ایفون", "15", "pro", "max256gb"},
		},
		{
			name: "split_on_zwnj",
			in:   "کتاب\u200cهای برنامه\u200cنویسی",
			want: []string{"کتاب", "های", "برنامه", "نویسی"},
		},
		{
			name: "strip_punctuation",
			in:   "سلام، دنیا! (تست: Go-1.26)",
			want: []string{"سلام", "دنیا", "تست", "go", "1", "26"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := Tokenize(Normalize(tc.in))
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Tokenize(%q) = %#v, want %#v", tc.in, got, tc.want)
			}
		})
	}
}

func TestDefaultAnalyzer(t *testing.T) {
	a := NewDefaultAnalyzer(true)

	// Verify equivalent output across ZWNJ, Arabic letter, and digit variations.
	variants := []string{
		"گوشی‌های موبایل آیفون ۱۵",
		"گوشي هاي موبايل ایفون 15",
		"گوشی های موبایلِ آیفون ١٥",
	}

	want := []string{"گوشی", "موبایل", "ایفون", "15"}
	for _, v := range variants {
		got := a.Analyze(v)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Analyze(%q) = %#v, want %#v", v, got, want)
		}
	}

	// Verify behavior when stop-word filtering is disabled.
	noStop := NewDefaultAnalyzer(false)
	got := noStop.Analyze("کتاب در خانه است")
	wantAll := []string{"کتاب", "در", "خانه", "است"}
	if !reflect.DeepEqual(got, wantAll) {
		t.Errorf("WithoutStopwords Analyze() = %#v, want %#v", got, wantAll)
	}
}
