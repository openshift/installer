package crypto

import (
	"math"
)

// rsaSecurityBits returns the estimated maximum security strength of an RSA
// modulus of the given bit length, ES(nBits) from NIST SP 800-56B Rev. 2
// Appendix D: the GNFS-based estimate E rounded to the nearest multiple of
// eight.
//
// The estimate covers every modulus size, including sizes NIST SP 800-57
// Part 1 Table 2 does not list (7168 -> 192, 16384 -> 272). It is not that
// table: at 7680 and 15360 bits it gives 200 and 264, where SP 800-57 lists
// 192 and 256.
//
// It is pure arithmetic over the NIST estimate and applies no floor: sizes
// below MinRSAKeySize get their computed estimate like any other size.
// Rejecting sub-floor sizes is KeySpec.Validate's job, and
// KeySpec.SecurityLevel only calls this for specs that Validate accepts.
func rsaSecurityBits(bits int) int {
	return int(math.Round(rsaStrengthEstimate(bits)/8) * 8)
}

// rsaStrengthEstimate returns E, the unrounded security strength estimate
// for an RSA modulus of nBits bits from NIST SP 800-56B Rev. 2 Appendix D:
//
//	E = (1.923 * cbrt(nBits*ln2) * cbrt(ln(nBits*ln2)^2) - 4.69) / ln2
func rsaStrengthEstimate(nBits int) float64 {
	x := float64(nBits) * math.Ln2
	return (1.923*math.Cbrt(x)*math.Cbrt(math.Pow(math.Log(x), 2)) - 4.69) / math.Ln2
}
