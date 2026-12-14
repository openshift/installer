package azure

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Azure/go-autorest/autorest"
	utilerrors "k8s.io/apimachinery/pkg/util/errors"
)

func TestAggregateDNSErrorsReturnsAuthenticationErrorDirectly(t *testing.T) {
	otherErr := errors.New("unrelated failure")
	authErr := fmt.Errorf("failed to delete DNS record: %w", autorest.DetailedError{StatusCode: http.StatusForbidden, Message: "forbidden"})

	got := aggregateDNSErrors([]error{otherErr, authErr})
	if got != authErr {
		t.Fatalf("aggregateDNSErrors() = %v, want the authorization error directly", got)
	}
	if !isAuthError(got) {
		t.Fatalf("aggregateDNSErrors() = %v, isAuthError returned false", got)
	}
}

func TestAggregateDNSErrorsAggregatesOtherFailures(t *testing.T) {
	errs := []error{errors.New("first failure"), errors.New("second failure")}
	got := aggregateDNSErrors(errs)

	if _, ok := got.(utilerrors.Aggregate); !ok {
		t.Fatalf("aggregateDNSErrors() type = %T, want utilerrors.Aggregate", got)
	}
}
