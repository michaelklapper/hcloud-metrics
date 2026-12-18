// Package units formats sizes for people.
package units

import "fmt"

// prefixes are the SI prefixes from kilo to peta.
const prefixes = "kMGTP"

// Bytes formats a byte count with SI units (kB, MB, GB, TB), as Hetzner does.
func Bytes(b float64) string {
	if b < 1000 {
		return fmt.Sprintf("%.0f B", b)
	}
	v, i := b/1000, 0
	for v >= 1000 && i < len(prefixes)-1 {
		v /= 1000
		i++
	}
	return fmt.Sprintf("%.1f %cB", v, prefixes[i])
}
