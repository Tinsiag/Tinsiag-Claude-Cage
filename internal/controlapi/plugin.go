package controlapi

import "time"

// Page tools can wait for a native dialog. The gateway must leave time
// for the controller to return the tool's own timeout response.
const (
	HostViewCallPath = "/api/host-tools/call"
	HostViewCallWait = 60 * time.Second
)
