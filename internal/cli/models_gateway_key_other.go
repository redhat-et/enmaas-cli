//go:build !unix

package cli

import "os"

const gatewayKeyOpenFlags = os.O_RDONLY
