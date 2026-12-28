package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"motty/internal/selfupdate"
)

func runInstallRPM(args []string) int {
	flags := flag.NewFlagSet(selfupdate.RPMCommand, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("path", "", "")
	version := flags.String("version", "", "")
	signature := flags.String("signature", "", "")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return 2
	}
	if err := selfupdate.RunPrivilegedRPM(*path, *version, *signature); err != nil {
		fmt.Fprintln(os.Stderr, "motty install-rpm:", err)
		return 1
	}
	return 0
}
