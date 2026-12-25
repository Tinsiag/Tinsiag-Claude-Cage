package workbench

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

// The data key of the local account seals the password vault and unlocks the
// keyring inside the environment, so it travels with an exported environment.
// The account that imports one keeps its name and password, and seals that
// key in place of its own.

const accountKeyIDDomain = "Cage environment archive v1"

// errNoAccountPassword concerns an account that only trusts this computer.
var errNoAccountPassword = errors.New("请先在本机的「设置 → 账户」设置密码，再导出或导入环境")

// accountKeyID tells whether two environments belong to the same data key
// without revealing anything about it.
func accountKeyID(key []byte) string {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(accountKeyIDDomain))
	return hex.EncodeToString(mac.Sum(nil)[:16])
}

// keyID identifies the data key in use. It is empty while Cage is locked.
func (a *localAccount) keyID() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.key) != 32 {
		return ""
	}
	return accountKeyID(a.key)
}

// transferKey verifies the password and returns a copy of the data key.
func (a *localAccount) transferKey(password string) ([]byte, error) {
	if a == nil {
		return nil, errors.New("请先解锁 Cage")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.transferKeyLocked(password)
}

func (a *localAccount) transferKeyLocked(password string) ([]byte, error) {
	if a.record != nil && a.record.TrustedDevice != "" {
		return nil, errNoAccountPassword
	}
	if a.record == nil || len(a.key) != 32 {
		return nil, errors.New("请先解锁 Cage")
	}
	if time.Now().Before(a.nextAttempt) {
		return nil, errors.New("请稍后再试")
	}
	key, err := openAccountKey(a.record, password)
	if err != nil {
		a.nextAttempt = time.Now().Add(time.Second)
		return nil, errors.New("Cage 账户密码不正确")
	}
	a.nextAttempt = time.Time{}
	return key, nil
}

// adoptedRecordLocked is this account with the data key of an imported
// environment. The recovery key and the grants that unlock without a password
// seal the old data key, so they end with it.
func (a *localAccount) adoptedRecordLocked(password string, key []byte) (*accountRecord, error) {
	record, err := a.passwordRecord(key, password)
	if err != nil {
		return nil, err
	}
	record.Recovery, record.TrustedUnlock, record.Devices = nil, nil, nil
	return record, nil
}

// trustedDevicesDir holds the credentials that unlock Cage for this system
// user without a password.
func trustedDevicesDir() (string, error) {
	base, _ := os.UserConfigDir()
	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
	}
	if !filepath.IsAbs(base) {
		return "", errors.New("无法确定本机系统用户配置目录")
	}
	return filepath.Join(base, "Cage", "trusted-local"), nil
}
