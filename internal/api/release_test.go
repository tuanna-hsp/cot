//go:build !dev

package api_test

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"

	"github.com/sugetek/twinbox/internal/client"
)

func TestDevHeaderIgnoredInReleaseBuilds(t *testing.T) {
	c := serve(t, os.Getuid()+12345)
	c.DevUser = "admin"
	err := c.Do(context.Background(), "GET", "/api/v1/whoami", nil, nil)
	var ae *client.Error
	if !errors.As(err, &ae) || ae.Status != http.StatusUnauthorized {
		t.Fatalf("dev header accepted in a release build: %v", err)
	}
}
