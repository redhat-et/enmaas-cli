//go:build unix

package cli

import (
	"os"
	"syscall"
)

const gatewayKeyOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK
