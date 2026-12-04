package azure

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/openshift/installer/pkg/types/azure"
)

func TestEnvironment(t *testing.T) {
	cases := []struct {
		cloudName   azure.CloudEnvironment
		expected    string
		expectedErr string
	}{
		{cloudName: azure.PublicCloud, expected: "public"},
		{cloudName: azure.USGovernmentCloud, expected: "usgovernment"},
		{cloudName: azure.ChinaCloud, expected: "china"},
		{cloudName: azure.GermanCloud, expected: "german"},
		{cloudName: azure.USSecCloud, expected: ""},
		{cloudName: azure.USNatCloud, expected: ""},
		{cloudName: azure.StackCloud, expected: ""},
		{cloudName: "UnknownCloud", expectedErr: `unsupported cloud name "UnknownCloud"`},
	}

	for _, tc := range cases {
		t.Run(string(tc.cloudName), func(t *testing.T) {
			env, err := environment(tc.cloudName)
			if tc.expectedErr != "" {
				assert.EqualError(t, err, tc.expectedErr)
				return
			}
			assert.NoError(t, err)
			assert.Equal(t, tc.expected, env)
		})
	}
}
