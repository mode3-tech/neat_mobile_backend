package registerv2

import (
	"context"
	"testing"

	"neat_mobile_app_backend/models"

	"github.com/DATA-DOG/go-sqlmock"
)

// The demo registration must report "completed", like a real one, so the app
// treats it as finished.
func TestRegisterDemo_ReturnsCompleted(t *testing.T) {
	h := newPendingHarness(t)
	h.mock.ExpectQuery(`SELECT \* FROM "wallet_user_devices"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user_id", "device_id"}).AddRow("d1", "demo-user", "dev-1"))

	req := OptimusRegisterRequest{Device: DeviceRegisteration{DeviceID: "dev-1"}}
	resp, err := h.s.registerDemo(context.Background(), &models.User{ID: "demo-user"}, req, "127.0.0.1")
	if err != nil {
		t.Fatalf("registerDemo: %v", err)
	}
	if resp.Status != RegistrationStatusCompleted {
		t.Fatalf("status = %q, want %q", resp.Status, RegistrationStatusCompleted)
	}
	if resp.AccessToken == "" || resp.RefreshToken == "" {
		t.Fatalf("missing tokens: %+v", resp)
	}
	if err := h.mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}
