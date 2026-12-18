package azure

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/Azure/go-autorest/autorest"
	"github.com/microsoftgraph/msgraph-sdk-go/models"
)

func TestIsAuthErrorWithJoinedErrors(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{
			name: "authorization failure after server error",
			err: errors.Join(
				fmt.Errorf("server failure: %w", autorest.DetailedError{StatusCode: http.StatusInternalServerError}),
				fmt.Errorf("authorization failure: %w", autorest.DetailedError{StatusCode: http.StatusForbidden}),
			),
			want: true,
		},
		{
			name: "wrapped joined authorization failure after server error",
			err: fmt.Errorf("cleanup failed: %w", errors.Join(
				fmt.Errorf("server failure: %w", autorest.DetailedError{StatusCode: http.StatusInternalServerError}),
				fmt.Errorf("authorization failure: %w", autorest.DetailedError{StatusCode: http.StatusForbidden}),
			)),
			want: true,
		},
		{
			name: "server failure without authorization error",
			err: errors.Join(
				fmt.Errorf("server failure: %w", autorest.DetailedError{StatusCode: http.StatusInternalServerError}),
				errors.New("unrelated failure"),
			),
			want: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := isAuthError(tt.err); got != tt.want {
				t.Fatalf("isAuthError() = %t, want %t", got, tt.want)
			}
		})
	}
}

func TestGroupFromID(t *testing.T) {
	tests := []struct {
		name string
		id   string
		want string
	}{
		{
			name: "valid resource ID",
			id:   "/subscriptions/sub/resourceGroups/group/providers/Microsoft.Network/dnszones/example.com",
			want: "group",
		},
		{name: "empty ID"},
		{name: "short ID", id: "/subscriptions/sub"},
		{name: "missing resource group", id: "/subscriptions/sub/resourceGroups"},
		{name: "empty resource group", id: "/subscriptions/sub/resourceGroups/"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := groupFromID(tc.id); got != tc.want {
				t.Fatalf("groupFromID(%q) = %q, want %q", tc.id, got, tc.want)
			}
		})
	}
}

func TestApplicationToDelete(t *testing.T) {
	validID := "application-id"
	validApp := models.NewApplication()
	validApp.SetId(&validID)

	emptyID := ""
	emptyIDApp := models.NewApplication()
	emptyIDApp.SetId(&emptyID)

	var typedNilApp *models.Application
	tests := []struct {
		name    string
		apps    []models.Applicationable
		want    models.Applicationable
		wantErr bool
	}{
		{name: "no applications"},
		{name: "one nil application", apps: []models.Applicationable{nil}, wantErr: true},
		{name: "one typed nil application", apps: []models.Applicationable{typedNilApp}, wantErr: true},
		{name: "application with nil ID", apps: []models.Applicationable{models.NewApplication()}, wantErr: true},
		{name: "application with empty ID", apps: []models.Applicationable{emptyIDApp}, wantErr: true},
		{name: "one valid application", apps: []models.Applicationable{validApp}, want: validApp},
		{name: "multiple applications", apps: []models.Applicationable{validApp, validApp}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := applicationToDelete(tt.apps)
			if (err != nil) != tt.wantErr {
				t.Fatalf("applicationToDelete() error = %v, wantErr %t", err, tt.wantErr)
			}
			if got != tt.want {
				t.Fatalf("applicationToDelete() = %v, want same application %v", got, tt.want)
			}
		})
	}
}
