package api

import (
	"errors"
	"strings"
	"testing"

	"github.com/bengearig/ralph/internal/domain"
)

func TestCheckLoopback(t *testing.T) {
	t.Parallel()
	for _, listen := range []string{
		"127.0.0.1:8080", "127.1.2.3:8080", "[::1]:8080", "[::ffff:127.0.0.1]:8080", "localhost:8080", "127.0.0.1:0",
	} {
		t.Run(listen, func(t *testing.T) {
			t.Parallel()
			if err := CheckLoopback(listen); err != nil {
				t.Errorf("CheckLoopback(%q) = %v, want nil", listen, err)
			}
		})
	}

	for _, listen := range []string{
		":8080", "0.0.0.0:8080", "[::]:8080", "192.168.1.1:8080", "example.com:8080",
		"localhost.example.com:8080", "[::ffff:192.168.1.1]:8080", "[::1%lo]:8080",
	} {
		t.Run(listen, func(t *testing.T) {
			t.Parallel()
			err := CheckLoopback(listen)
			if !errors.Is(err, domain.ErrInvalid) {
				t.Fatalf("CheckLoopback(%q) = %v, want one wrapping domain.ErrInvalid", listen, err)
			}
			for _, want := range []string{"--allow-non-loopback", "TLS", "reverse proxy"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q lacks %q", err, want)
				}
			}
		})
	}

	for _, listen := range []string{"", "localhost", "127.0.0.1", "::1:8080"} {
		t.Run("malformed "+listen, func(t *testing.T) {
			t.Parallel()
			if err := CheckLoopback(listen); !errors.Is(err, domain.ErrInvalid) {
				t.Errorf("CheckLoopback(%q) = %v, want one wrapping domain.ErrInvalid", listen, err)
			}
		})
	}
}
