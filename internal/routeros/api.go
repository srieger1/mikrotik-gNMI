package routeros

import (
	"context"
	"crypto/tls"
	"errors"
	"net"

	"github.com/n4tash4/mikrotik-gNMI/internal/rosapi"
)

// ErrNoAPI means the fleet has no api-ssl port, so listen is off.
var ErrNoAPI = errors.New("routeros api: no api-ssl port configured")

// API opens an api-ssl session to the device, as the client's user. The dial
// goes through the same allow list as REST, and the device certificate is
// checked against the same roots and name.
func (c *Client) API(ctx context.Context) (*rosapi.Conn, error) {
	f := c.fleet
	if f == nil || f.APIPort == "" {
		return nil, ErrNoAPI
	}
	f.init()
	raw, err := f.dial(ctx, "tcp", net.JoinHostPort(c.host, f.APIPort))
	if err != nil {
		return nil, err
	}
	tc := tls.Client(raw, &tls.Config{RootCAs: f.Roots, ServerName: c.host, MinVersion: tls.VersionTLS12})
	if err := tc.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, err
	}
	return rosapi.New(ctx, tc, c.user, c.pass)
}
