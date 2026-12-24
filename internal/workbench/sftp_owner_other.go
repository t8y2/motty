//go:build !unix

package workbench

import (
	"os"

	"motty/internal/sftpclient"
)

func fillLocalOwnership(*sftpclient.Entry, os.FileInfo) {}
