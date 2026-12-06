// Command fakecnb serves one git repository (alice/backups) over smart HTTP the
// way CNB does, for the CNB sync end-to-end script (tools/e2e/cnb_e2e.txt). It
// runs `git http-backend` on a bare repository in a temporary directory, listens
// on loopback only, accepts one login (user cnb, token cnb-e2e), and logs every
// request. Git must be installed.
//
//	go run ./tools/fakecnb 19002
package main

import (
	"log"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const token = "cnb-e2e"

func main() {
	if len(os.Args) != 2 {
		log.Fatal("usage: fakecnb <port>")
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		log.Fatal(err)
	}
	root, err := os.MkdirTemp("", "fakecnb")
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(root)
	bare := filepath.Join(root, "alice", "backups.git")
	for _, args := range [][]string{{"init", "--bare", "--initial-branch=main", bare}, {"-C", bare, "config", "http.receivepack", "true"}} {
		if out, err := exec.Command(gitPath, args...).CombinedOutput(); err != nil {
			log.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	backend := &cgi.Handler{Path: gitPath, Args: []string{"http-backend"}, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}}
	http.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		log.Printf("%s %s", r.Method, r.URL.String())
		if user, password, ok := r.BasicAuth(); !ok || user != "cnb" || password != token {
			w.Header().Set("WWW-Authenticate", `Basic realm="cnb"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		r.URL.Path = strings.Replace(r.URL.Path, "/alice/backups/", "/alice/backups.git/", 1)
		backend.ServeHTTP(w, r)
	})
	log.Fatal(http.ListenAndServe("127.0.0.1:"+os.Args[1], nil))
}
