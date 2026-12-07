// Command fakegitea is a tiny Gitea repository file API in memory for the
// git-service sync end-to-end script (tools/e2e/gitea_e2e.txt). It listens on
// loopback only, serves one repository (alice/backups), accepts one token
// (token gitea-e2e), honours the blob sha an update replaces, and logs every
// request together with the commits it makes.
//
//	go run ./tools/fakegitea 19001
package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
)

const (
	token = "gitea-e2e"
	file  = "/api/v1/repos/alice/backups/contents/motty/backup.mottybak"
)

type repository struct {
	mu      sync.Mutex
	data    []byte
	commits int
}

func (repo *repository) tag() string {
	sum := sha256.Sum256(repo.data)
	return hex.EncodeToString(sum[:])
}

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: fakegitea <port>")
	}
	repo := &repository{}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		repo.mu.Lock()
		defer repo.mu.Unlock()
		log.Printf("%s %s", r.Method, r.URL.String())
		write := func(status int, body any) {
			w.WriteHeader(status)
			json.NewEncoder(w).Encode(body)
		}
		if r.Header.Get("Authorization") != "token "+token {
			write(401, map[string]string{"message": "Bad credentials"})
			return
		}
		var body struct {
			Content string `json:"content"`
			SHA     string `json:"sha"`
			Branch  string `json:"branch"`
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/repos/alice/backups":
			write(200, map[string]string{"default_branch": "main", "full_name": "alice/backups"})
		case r.Method == http.MethodGet && r.URL.Path == file:
			if repo.commits == 0 {
				write(404, map[string]string{"message": "404 File Not Found"})
				return
			}
			write(200, map[string]any{"content": base64.StdEncoding.EncodeToString(repo.data), "sha": repo.tag(), "size": len(repo.data), "type": "file"})
		case r.Method == http.MethodPost && r.URL.Path == file:
			json.NewDecoder(r.Body).Decode(&body)
			if repo.commits != 0 {
				write(422, map[string]string{"message": "repository file already exists"})
				return
			}
			repo.data, _ = base64.StdEncoding.DecodeString(body.Content)
			repo.commits++
			log.Printf("commit %d (%d bytes) on %s", repo.commits, len(repo.data), body.Branch)
			write(201, map[string]any{"content": map[string]any{"sha": repo.tag()}})
		case r.Method == http.MethodPut && r.URL.Path == file:
			json.NewDecoder(r.Body).Decode(&body)
			if body.SHA != repo.tag() {
				write(422, map[string]string{"message": "sha does not match"})
				return
			}
			repo.data, _ = base64.StdEncoding.DecodeString(body.Content)
			repo.commits++
			log.Printf("commit %d (%d bytes) on %s", repo.commits, len(repo.data), body.Branch)
			write(200, map[string]any{"content": map[string]any{"sha": repo.tag()}})
		default:
			write(404, map[string]string{"message": "Not Found"})
		}
	})
	address := "127.0.0.1:" + os.Args[1]
	fmt.Println(strings.TrimSpace(address))
	log.Fatal(http.ListenAndServe(address, mux))
}
