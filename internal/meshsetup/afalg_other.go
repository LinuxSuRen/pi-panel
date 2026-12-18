//go:build !linux

package meshsetup

// aeadAvailable is Linux only; Status never reaches the crypto check on other
// platforms because they short-circuit on the platform itself.
func aeadAvailable() bool { return false }
