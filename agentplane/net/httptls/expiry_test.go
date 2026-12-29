package httptls

import (
	"crypto/tls"
	"net"
	"testing"
	"testing/synctest"
	"time"
)

func TestCancelExpiryKeepsConnectionOpen(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		raw, peer := net.Pipe()
		defer raw.Close()
		defer peer.Close()
		cancel := closeAtExpiry(tls.Client(raw, &tls.Config{}), time.Now().Add(time.Minute))
		cancel()
		time.Sleep(2 * time.Minute)
		synctest.Wait()
		if err := raw.SetDeadline(time.Time{}); err != nil {
			t.Fatalf("connection closed after cancelling expiry: %v", err)
		}
	})
}
