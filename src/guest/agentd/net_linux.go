package main

import "golang.org/x/sys/unix"

// loopbackUp brings up lo. Nothing else configures networking in the guest,
// and programs reach agentd's proxy listener at 127.0.0.1: while lo is down,
// listening there works but connecting doesn't. The kernel gives lo its
// 127.0.0.1 address when it comes up.
func loopbackUp() error {
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		return err
	}
	if err := unix.IoctlIfreq(fd, unix.SIOCGIFFLAGS, ifr); err != nil {
		return err
	}
	ifr.SetUint16(ifr.Uint16() | unix.IFF_UP)
	return unix.IoctlIfreq(fd, unix.SIOCSIFFLAGS, ifr)
}
