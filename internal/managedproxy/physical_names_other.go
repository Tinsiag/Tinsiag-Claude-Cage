//go:build !windows && !linux && !darwin

package managedproxy

import (
	"context"
	"net"
)

func manualEgressLinks(context.Context, []net.Interface) (manualLinks, error) {
	return nil, errHostNICUnreadable
}
