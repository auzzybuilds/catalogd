// Command catalogd is the single binary entry point for the Catalogd server,
// CLI client and demo seed.
package main

import (
	"os"

	"github.com/verkstaddev/catalogd/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
