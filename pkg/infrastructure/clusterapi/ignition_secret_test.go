package clusterapi

import (
	"testing"

	"github.com/stretchr/testify/assert"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clusterv1 "sigs.k8s.io/cluster-api/api/core/v1beta1" //nolint:staticcheck //CORS-3563
	"sigs.k8s.io/controller-runtime/pkg/client"
)

func TestValidateIgnitionSecret(t *testing.T) {
	cases := []struct {
		name    string
		secret  *corev1.Secret
		wantErr string
	}{
		{
			name:   "value is the user-data payload",
			secret: IgnitionSecret([]byte(`{"ignition":{"version":"3.4.0"}}`), "infra", "bootstrap"),
		},
		{
			name:    "nil secret",
			wantErr: "ignition secret is nil",
		},
		{
			name: "missing value",
			secret: &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "infra-bootstrap"},
				Data:       map[string][]byte{"format": []byte("ignition")},
			},
			wantErr: "ignition secret infra-bootstrap has an empty value",
		},
		{
			name: "blank value",
			secret: &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "infra-bootstrap"},
				Data:       map[string][]byte{"value": []byte(" \n")},
			},
			wantErr: "ignition secret infra-bootstrap has an empty value",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateIgnitionSecret(tc.secret)
			if tc.wantErr == "" {
				assert.NoError(t, err)
				return
			}
			assert.EqualError(t, err, tc.wantErr)
		})
	}
}

func TestPrependIgnitionSecrets(t *testing.T) {
	infra := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "gcp-machine"}}
	machine := &clusterv1.Machine{ObjectMeta: metav1.ObjectMeta{Name: "capi-machine"}}
	bootstrap := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ign-bootstrap"}}
	master := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "ign-master"}}

	got := prependIgnitionSecrets([]client.Object{infra, machine}, []*corev1.Secret{bootstrap, master})

	var names []string
	for _, obj := range got {
		names = append(names, obj.GetName())
	}
	assert.Equal(t, []string{"ign-bootstrap", "ign-master", "gcp-machine", "capi-machine"}, names)

	unchanged := prependIgnitionSecrets([]client.Object{machine}, nil)
	assert.Equal(t, []string{"capi-machine"}, objectNames(unchanged))
}

func objectNames(objs []client.Object) []string {
	names := make([]string, 0, len(objs))
	for _, obj := range objs {
		names = append(names, obj.GetName())
	}
	return names
}
