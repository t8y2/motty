package main

import (
	"io"
	"log"
	"net"
	"os"
	"sync"

	"github.com/pkg/sftp"
)

// E2E_SFTP_GBK=1 serves the SFTP subsystem from memory instead of the fixture
// root: a server whose file names are GBK bytes, as on an old Linux box set to
// zh_CN.GBK, next to names a newer tool wrote in UTF-8. It is in memory
// because some file systems (APFS) refuse a name that is not UTF-8, so the
// fixture directory cannot hold one on every machine that runs the checks.
// Every session sees the same files, and what a client writes stays until the
// server exits. The listing of /home/motty holds:
//
//	报告.txt      GBK bytes, a file
//	中文资料/     GBK bytes, a folder holding 测试.txt (GBK)
//	新建文件夹/   UTF-8, an empty folder
var (
	legacyNamesOnce     sync.Once
	legacyNamesHandlers sftp.Handlers
)

const legacyNamesHome = "/home/motty"

func legacyNamesEnabled() bool { return os.Getenv("E2E_SFTP_GBK") == "1" }

func serveLegacyNames(channel io.ReadWriteCloser) {
	legacyNamesOnce.Do(seedLegacyNames)
	server := sftp.NewRequestServer(channel, legacyNamesHandlers, sftp.WithStartDirectory(legacyNamesHome))
	_ = server.Serve()
	_ = server.Close()
}

func seedLegacyNames() {
	memory := sftp.InMemHandler()
	legacyNamesHandlers = memory
	near, far := net.Pipe()
	server := sftp.NewRequestServer(near, memory)
	go server.Serve()
	client, err := sftp.NewClientPipe(far, far)
	if err != nil {
		log.Fatalf("legacy names: %v", err)
	}
	defer client.Close()
	const (
		report  = "\xb1\xa8\xb8\xe6.txt"             // 报告.txt
		folder  = "\xd6\xd0\xce\xc4\xd7\xca\xc1\xcf" // 中文资料
		inside  = "\xb2\xe2\xca\xd4.txt"             // 测试.txt
		newName = "新建文件夹"
	)
	for _, directory := range []string{"/home", legacyNamesHome, legacyNamesHome + "/" + folder, legacyNamesHome + "/" + newName} {
		if err := client.Mkdir(directory); err != nil {
			log.Fatalf("legacy names: mkdir %q: %v", directory, err)
		}
	}
	for name, content := range map[string]string{
		legacyNamesHome + "/" + report:                "report in gbk\n",
		legacyNamesHome + "/" + folder + "/" + inside: "test in gbk\n",
	} {
		file, err := client.Create(name)
		if err != nil {
			log.Fatalf("legacy names: create %q: %v", name, err)
		}
		_, err = file.Write([]byte(content))
		if closeErr := file.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			log.Fatalf("legacy names: write %q: %v", name, err)
		}
	}
	logged := loggedWrites{files: memory.FilePut, cmds: memory.FileCmd}
	legacyNamesHandlers.FilePut, legacyNamesHandlers.FileCmd = logged, logged
	log.Printf("sftp legacy names ready under %s", legacyNamesHome)
}

// loggedWrites logs each name a client writes, as hex beside its text, so a
// check can see which encoding the write used: "legacy-write mkdir 2f..." .
type loggedWrites struct {
	files sftp.FileWriter
	cmds  sftp.FileCmder
}

func (w loggedWrites) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	log.Printf("legacy-write put %x %q", r.Filepath, r.Filepath)
	return w.files.Filewrite(r)
}

func (w loggedWrites) Filecmd(r *sftp.Request) error {
	log.Printf("legacy-write %s %x %q", r.Method, r.Filepath, r.Filepath)
	return w.cmds.Filecmd(r)
}
