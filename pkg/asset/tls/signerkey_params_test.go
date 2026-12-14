package tls

import (
	"testing"

	"github.com/stretchr/testify/assert"

	configv1alpha1 "github.com/openshift/api/config/v1alpha1"
	"github.com/openshift/installer/pkg/types"
	pkidefaults "github.com/openshift/installer/pkg/types/pki"
)

func TestSignerKeyParamsKeyConfig(t *testing.T) {
	rsa2048 := configv1alpha1.PKIKeyConfig{Algorithm: configv1alpha1.PKIKeyAlgorithmRSA, RSA: configv1alpha1.PKIRSAKeyConfig{KeySize: 2048}}
	p384 := configv1alpha1.PKIKeyConfig{Algorithm: configv1alpha1.PKIKeyAlgorithmECDSA, ECDSA: configv1alpha1.PKIECDSAKeyConfig{Curve: configv1alpha1.PKIECDSACurveP384}}

	cases := []struct {
		name     string
		enabled  bool
		profile  string
		expected configv1alpha1.PKIKeyConfig
	}{
		{name: "feature gate off", expected: rsa2048},
		{name: "Default profile", enabled: true, profile: types.PKIProfileDefault, expected: p384},
		{name: "Legacy profile", enabled: true, profile: types.PKIProfileLegacy, expected: rsa2048},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &SignerKeyParams{ConfigurablePKIEnabled: tc.enabled}
			if tc.enabled {
				spec, err := pkidefaults.SpecForProfile(tc.profile)
				if !assert.NoError(t, err) {
					return
				}
				s.Profile = spec
			}
			assert.Equal(t, tc.expected, s.KeyConfig())
		})
	}
}
