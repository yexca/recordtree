package domain

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"
	"regexp"
	"strings"
)

var sizePattern = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)` + spaceClass + `*(?i:([KMGT]?B))?$`)

var sizeUnits = map[string]int64{
	"":   1,
	"B":  1,
	"KB": 1 << 10,
	"MB": 1 << 20,
	"GB": 1 << 30,
	"TB": 1 << 40,
}

// ParseSizeText returns the bytes of a size such as "894.12 MB", rounded down, or nil when the
// text is not a size or does not fit in 64 bits.
func ParseSizeText(text string) *int64 {
	parts := sizePattern.FindStringSubmatch(Strip(text))
	if parts == nil {
		return nil
	}
	unit, ok := sizeUnits[strings.ToUpper(parts[2])]
	if !ok {
		return nil
	}
	amount, ok := new(big.Rat).SetString(parts[1])
	if !ok {
		return nil
	}
	amount.Mul(amount, new(big.Rat).SetInt64(unit))
	size := new(big.Int).Quo(amount.Num(), amount.Denom())
	if !size.IsInt64() {
		return nil
	}
	return new(size.Int64())
}

// CalculateMargin returns the free space to keep beside a download: percent of the selected bytes,
// but at least minMB mebibytes. Arguments are not negative, and a result that does not fit in 64
// bits is the largest int64, which no disk has free.
func CalculateMargin(selectedBytes, percent, minMB int64) int64 {
	hundredths, rest := selectedBytes/100, selectedBytes%100
	percentMargin := saturatingAdd(saturatingMul(hundredths, percent), saturatingMul(rest, percent)/100)
	return max(percentMargin, saturatingMul(minMB, 1<<20))
}

// CalculateRequiredBytes returns the selected bytes plus their margin.
func CalculateRequiredBytes(selectedBytes, percent, minMB int64) int64 {
	return saturatingAdd(selectedBytes, CalculateMargin(selectedBytes, percent, minMB))
}

// FormatBytes writes a size for people, such as "1.50 GB", or "-" for nil.
func FormatBytes(value *int64) string {
	if value == nil {
		return "-"
	}
	if *value < 1024 {
		return fmt.Sprintf("%d B", *value)
	}
	amount := float64(*value) / 1024
	for _, unit := range []string{"KB", "MB"} {
		if amount < 1024 {
			return fmt.Sprintf("%.2f %s", amount, unit)
		}
		amount /= 1024
	}
	return fmt.Sprintf("%.2f GB", amount)
}

func saturatingMul(a, b int64) int64 {
	high, low := bits.Mul64(uint64(a), uint64(b))
	if high != 0 || low > math.MaxInt64 {
		return math.MaxInt64
	}
	return int64(low)
}

func saturatingAdd(a, b int64) int64 {
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}
