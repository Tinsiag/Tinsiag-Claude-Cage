package guestprofile

import (
	"errors"
	"regexp"

	"github.com/Lee-xeo/Claude-Cage/shared/guestidentity"
)

// Migration holds only the public device values of a newly imported environment.
// Existing Linux installations may have a machine-id independent of the DMI UUID.
type Migration struct {
	Hardware  guestidentity.Identity `json:"hardware"`
	MachineID string                 `json:"machineId"`
}

var machineIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (m Migration) Validate(hostname string) error {
	if err := m.Hardware.Validate(); err != nil {
		return err
	}
	if m.Hardware.Hostname != hostname || !machineIDPattern.MatchString(m.MachineID) || m.MachineID == "00000000000000000000000000000000" {
		return errors.New("迁移包中的主机名或系统标识无效")
	}
	return nil
}

// IdentityInfo describes the current persisted hardware/machine identity of a
// Lima instance without starting it.
type IdentityInfo struct {
	VMType          string
	Identity        *guestidentity.Identity
	HasVZIdentifier bool
}
