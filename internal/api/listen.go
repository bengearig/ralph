package api

import (
	"fmt"
	"net"

	"github.com/bengearig/ralph/internal/domain"
)

// CheckLoopback returns an error wrapping domain.ErrInvalid unless the host of
// the listen address is localhost or a loopback IP. Names are not looked up.
func CheckLoopback(listen string) error {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("%w: listen address %q is not host:port", domain.ErrInvalid, listen)
	}
	if host == "localhost" || net.ParseIP(host).IsLoopback() {
		return nil
	}
	return fmt.Errorf("%w: listen address %q is not loopback; pass --allow-non-loopback to listen on it, with TLS provided by a reverse proxy", domain.ErrInvalid, listen)
}
