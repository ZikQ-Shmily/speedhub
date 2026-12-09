//go:build !linux

package agent

import "syscall"

func dialerControlBindDevice(ifaceName string) func(network, address string, c syscall.RawConn) error {
	return nil
}
