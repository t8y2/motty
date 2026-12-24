//go:build !unix

package workbench

import (
	"os"

	"motty/internal/sftpclient"
)

type localOwnershipResolver struct{}

func (*localOwnershipResolver) fill(*sftpclient.Entry, os.FileInfo) {}
