// Package units formats sizes for people.
package units

import "fmt"

// Bytes formats a byte count with SI units (kB, MB, GB, TB), as Hetzner does.
func Bytes(b float64) string {
	if b < 1000 {
		return fmt.Sprintf("%.0f B", b)
	}
	units := []string{"kB", "MB", "GB", "TB", "PB"}
	v := b
	i := -1
	for v >= 1000 && i < len(units)-1 {
		v /= 1000
		i++
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
