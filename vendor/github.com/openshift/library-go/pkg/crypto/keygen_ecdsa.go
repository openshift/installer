package crypto

import (
	"crypto/elliptic"
	"fmt"
)

// ECDSACurve identifies a named ECDSA curve.
type ECDSACurve string

const (
	// P256 specifies the NIST P-256 curve (secp256r1), providing 128-bit security.
	P256 ECDSACurve = "P256"
	// P384 specifies the NIST P-384 curve (secp384r1), providing 192-bit security.
	P384 ECDSACurve = "P384"
	// P521 specifies the NIST P-521 curve (secp521r1), providing 256-bit security.
	P521 ECDSACurve = "P521"
)

// ecdsaCurves is the single source of truth for the supported ECDSA curves:
// the standard-library curve used for generation, and the security strength
// of ECDSA on the curve as given by NIST SP 800-57 Part 1 Rev. 5 Table 2 for
// the curve's order size. A curve added here is available to both
// ellipticCurveFor and ecdsaCurveBits.
var ecdsaCurves = map[ECDSACurve]struct {
	curve elliptic.Curve
	bits  int
}{
	P256: {elliptic.P256(), 128},
	P384: {elliptic.P384(), 192},
	P521: {elliptic.P521(), 256},
}

// ellipticCurveFor returns the standard-library curve for a named ECDSA curve.
func ellipticCurveFor(curve ECDSACurve) (elliptic.Curve, error) {
	info, ok := ecdsaCurves[curve]
	if !ok {
		return nil, fmt.Errorf("unsupported ECDSA curve: %q", curve)
	}
	return info.curve, nil
}

// ecdsaCurveBits returns the security strength of ECDSA on curve, as given
// by NIST SP 800-57 Part 1 Rev. 5 Table 2 for the curve's order size.
func ecdsaCurveBits(curve ECDSACurve) (int, error) {
	info, ok := ecdsaCurves[curve]
	if !ok {
		return 0, fmt.Errorf("unsupported ECDSA curve: %q", curve)
	}
	return info.bits, nil
}
