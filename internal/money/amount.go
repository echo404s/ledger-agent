// Package money provides exact CNY amount parsing and formatting. Amounts are
// represented as integer fen so arithmetic never uses binary floating point.
package money

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ParseAmount parses a positive CNY decimal string into integer fen.
// It accepts digits with an optional fractional part of at most two places.
func ParseAmount(input string) (int64, error) {
	s := strings.TrimSpace(input)
	if s == "" {
		return 0, fmt.Errorf("amount is required")
	}

	wholePart, fractionPart, hasFraction := strings.Cut(s, ".")
	if wholePart == "" {
		return 0, fmt.Errorf("amount %q has no whole-number digits", input)
	}
	for i := 0; i < len(wholePart); i++ {
		if wholePart[i] < '0' || wholePart[i] > '9' {
			return 0, fmt.Errorf("amount %q must be a plain positive decimal", input)
		}
	}

	var fractionCents uint64
	if hasFraction {
		if len(fractionPart) == 0 || len(fractionPart) > 2 {
			return 0, fmt.Errorf("amount %q must have at most two decimal places", input)
		}
		for i := 0; i < len(fractionPart); i++ {
			if fractionPart[i] < '0' || fractionPart[i] > '9' {
				return 0, fmt.Errorf("amount %q must be a plain positive decimal", input)
			}
		}
		fractionCents = uint64(fractionPart[0] - '0')
		if len(fractionPart) == 2 {
			fractionCents = fractionCents*10 + uint64(fractionPart[1]-'0')
		} else {
			fractionCents *= 10
		}
	}

	whole, err := strconv.ParseUint(wholePart, 10, 64)
	if err != nil || whole > (uint64(math.MaxInt64)-fractionCents)/100 {
		return 0, fmt.Errorf("amount %q is out of range", input)
	}
	minor := whole*100 + fractionCents
	if minor == 0 {
		return 0, fmt.Errorf("amount must be greater than zero")
	}
	return int64(minor), nil
}

// FormatAmount formats signed integer fen as a decimal CNY string with exactly
// two fractional digits.
func FormatAmount(minor int64) string {
	negative := minor < 0
	var magnitude uint64
	if negative {
		magnitude = uint64(-(minor + 1)) + 1
	} else {
		magnitude = uint64(minor)
	}
	if negative {
		return fmt.Sprintf("-%d.%02d", magnitude/100, magnitude%100)
	}
	return fmt.Sprintf("%d.%02d", magnitude/100, magnitude%100)
}
