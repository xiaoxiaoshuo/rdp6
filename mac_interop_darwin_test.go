package main

import (
	"errors"
	"net"
	"syscall"
)

// The standalone Go host fixture on Darwin is limited to loopback with
// ifIndex zero. All production macOS network operations are in macos/src.
func chooseInterface(_ *net.UDPConn, _ uint32) error {
	return errors.New("test fixture only supports loopback")
}
func packetTooLarge(e error) bool { return errors.Is(e, syscall.EMSGSIZE) }
