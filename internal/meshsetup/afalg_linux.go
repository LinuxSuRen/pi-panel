//go:build linux

package meshsetup

import "golang.org/x/sys/unix"

// aeadAvailable reports whether the kernel can do AES-CCM through AF_ALG.
//
// bluetooth-meshd runs exactly this check before serving org.bluez.mesh: when
// the ell library cannot open an AEAD cipher the daemon logs "Mesh Crypto
// functions unavailable" and never takes the D-Bus name, so systemd waits for
// the bus name until its start timeout and restarts the unit forever. Loading
// algif_aead is a kernel side fix, not a BlueZ one.
func aeadAvailable() bool {
	fd, err := unix.Socket(unix.AF_ALG, unix.SOCK_SEQPACKET|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return false
	}
	defer unix.Close(fd)
	return unix.Bind(fd, &unix.SockaddrALG{Type: "aead", Name: "ccm(aes)"}) == nil
}
