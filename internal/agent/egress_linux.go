//go:build linux

package agent

import "syscall"

// dialerControlBindDevice binds outbound sockets to a specific Linux/OpenWrt network interface
// using SO_BINDTODEVICE so policy routing / utun default routes are bypassed when probing physical WAN/LAN interfaces.
func dialerControlBindDevice(ifaceName string) func(network, address string, c syscall.RawConn) error {
	if ifaceName == "" {
		return nil
	}
	return func(network, address string, c syscall.RawConn) error {
		var sockErr error
		if err := c.Control(func(fd uintptr) {
			sockErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, ifaceName)
		}); err != nil {
			return err
		}
		return sockErr
	}
}
