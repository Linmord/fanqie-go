//go:build !windows

package main

import _ "embed"

//go:embed bin/fanqie-server
var serverBinary []byte
