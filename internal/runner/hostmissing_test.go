package runner

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/kojio145/palaterm/internal/model"
)

// A device saved without an address (v1.10.15) is not dialed: an empty
// host would be this PC itself. It fails with the reason, at once.
func TestDeviceWithoutAddressIsNotDialed(t *testing.T) {
	for _, conn := range []model.ConnMethod{model.ConnSSH, model.ConnTelnet} {
		dev := &model.Device{Name: "lab-sw1", Conn: conn, OSType: "generic", Username: "ops", Password: "pw", Enabled: true}
		s := model.DefaultSettings()
		s.LogDir = t.TempDir()
		start := time.Now()
		res := New(testRegistry()).RunDevice(context.Background(), dev, nil, s, s.LogDir, time.Now(), nil)
		if res.Success || !strings.Contains(res.Error, model.HostMissingMsg) {
			t.Errorf("%s: success=%v error=%q", conn, res.Success, res.Error)
		}
		if time.Since(start) > 3*time.Second {
			t.Errorf("%s: took %v — something was dialed", conn, time.Since(start))
		}
	}
}
