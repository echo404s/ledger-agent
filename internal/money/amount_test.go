package money

import (
	"math"
	"testing"
)

func TestParseAmount(t *testing.T) {
	valid := []struct {
		name  string
		input string
		want  int64
	}{
		{name: "integer yuan", input: "28", want: 2800},
		{name: "one fen", input: "0.01", want: 1},
		{name: "one decimal place", input: "28.5", want: 2850},
		{name: "two decimal places", input: "28.50", want: 2850},
		{name: "surrounding whitespace", input: " 19.99 ", want: 1999},
		{name: "leading zeros", input: "001.20", want: 120},
		{name: "maximum int64 fen", input: "92233720368547758.07", want: math.MaxInt64},
	}
	for _, tc := range valid {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseAmount(tc.input)
			if err != nil {
				t.Fatalf("ParseAmount(%q): %v", tc.input, err)
			}
			if got != tc.want {
				t.Fatalf("ParseAmount(%q) = %d, want %d", tc.input, got, tc.want)
			}
		})
	}

	invalid := []struct {
		name  string
		input string
	}{
		{name: "empty", input: ""},
		{name: "whitespace only", input: "   "},
		{name: "zero", input: "0"},
		{name: "zero with decimals", input: "0.00"},
		{name: "negative", input: "-1.00"},
		{name: "leading plus", input: "+1.00"},
		{name: "missing whole part", input: ".50"},
		{name: "missing fraction", input: "28."},
		{name: "three decimal places", input: "1.234"},
		{name: "thousands separator", input: "1,000.00"},
		{name: "scientific notation", input: "1e2"},
		{name: "currency symbol", input: "￥28"},
		{name: "unit suffix", input: "28元"},
		{name: "non numeric", input: "abc"},
		{name: "one fen above int64", input: "92233720368547758.08"},
		{name: "uint64 overflow", input: "999999999999999999999999999"},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ParseAmount(tc.input); err == nil {
				t.Fatalf("ParseAmount(%q) = %d, want error", tc.input, got)
			}
		})
	}
}

func TestFormatAmount(t *testing.T) {
	tests := []struct {
		input int64
		want  string
	}{
		{input: 0, want: "0.00"},
		{input: 1, want: "0.01"},
		{input: 10, want: "0.10"},
		{input: 2850, want: "28.50"},
		{input: math.MaxInt64, want: "92233720368547758.07"},
		{input: -1, want: "-0.01"},
		{input: -2850, want: "-28.50"},
		{input: math.MinInt64, want: "-92233720368547758.08"},
	}
	for _, tc := range tests {
		if got := FormatAmount(tc.input); got != tc.want {
			t.Errorf("FormatAmount(%d) = %q, want %q", tc.input, got, tc.want)
		}
	}
}
